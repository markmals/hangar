package registry

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func compile(t *testing.T, schema map[string]any) *jsonschema.Schema {
	t.Helper()
	raw, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource("mem://schema.json", doc); err != nil {
		t.Fatal(err)
	}
	compiled, err := compiler.Compile("mem://schema.json")
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	return compiled
}

func instance(t *testing.T, text string) any {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		t.Fatalf("not JSON: %v\n%s", err, text)
	}
	return v
}

func outputSchema(t *testing.T, id string) *jsonschema.Schema {
	t.Helper()
	c, ok := Lookup(id)
	if !ok {
		t.Fatalf("no command %s", id)
	}
	schema, err := OutputSchema(c)
	if err != nil {
		t.Fatal(err)
	}
	return compile(t, schema)
}

func TestEveryExampleResultObeysTheCommandsOutputSchema(t *testing.T) {
	for _, c := range Commands() {
		schema, err := OutputSchema(c)
		if err != nil {
			t.Fatalf("%s: %v", c.ID, err)
		}
		compiled := compile(t, schema)
		for _, ex := range c.Examples {
			if ex.Result == "" {
				continue
			}
			if err := compiled.Validate(instance(t, ex.Result)); err != nil {
				t.Errorf("%s: example %q: %v", c.ID, ex.Description, err)
			}
		}
	}
}

func TestEveryExampleErrorObeysTheErrorEnvelopeSchema(t *testing.T) {
	compiled := compile(t, ErrorSchema())
	for _, c := range Commands() {
		for _, ex := range c.Examples {
			if ex.Error == "" {
				continue
			}
			if err := compiled.Validate(instance(t, ex.Error)); err != nil {
				t.Errorf("%s: example %q: %v", c.ID, ex.Description, err)
			}
		}
	}
}

func TestEveryExampleHasExactlyOneOfResultAndError(t *testing.T) {
	for _, c := range Commands() {
		for _, ex := range c.Examples {
			if (ex.Result == "") == (ex.Error == "") {
				t.Errorf("%s: example %q must set exactly one of Result and Error", c.ID, ex.Description)
			}
		}
	}
}

func TestHostMutationOutputRequiresTheHost(t *testing.T) {
	compiled := outputSchema(t, "repos.enable")
	receipt := `{"target":"markmals/ref","dryRun":true,"outcome":"enabled","scaleSet":{"id":null,"name":"tangerine"},"variable":{"name":"LINUX_RUNNER","value":"tangerine"},"changes":[],"caveats":[],"actor":{"type":"ssh-key","name":"mark-mac"}}`
	if err := compiled.Validate(instance(t, receipt)); err == nil {
		t.Error("a receipt without host validated")
	}
	withHost := `{"host":"tangerine",` + receipt[1:]
	if err := compiled.Validate(instance(t, withHost)); err != nil {
		t.Errorf("a receipt with host and a null scale set ID failed: %v", err)
	}
}

func TestFanoutPageOutputWrapsEachItemWithItsHost(t *testing.T) {
	compiled := outputSchema(t, "jobs.list")
	job := `{"id":1,"repository":"markmals/ref","workflow":"CI","workflowRef":"r","job":"Check","state":"running","acquiredAt":"2026-12-16T18:10:02Z"}`
	page := func(item string) string {
		return `{"items":[` + item + `],"hasMore":false,"nextCursor":null,"partial":true,"unreachable":[{"host":"b","error":{"code":"UNAVAILABLE","message":"b did not answer","retryable":true,"details":{},"suggestions":[]}}]}`
	}
	if err := compiled.Validate(instance(t, page(job))); err == nil {
		t.Error("an item without host validated")
	}
	if err := compiled.Validate(instance(t, page(`{"host":"a",`+job[1:]))); err != nil {
		t.Errorf("a labeled item failed: %v", err)
	}
	if err := compiled.Validate(instance(t, `{"items":[],"partial":false,"unreachable":[]}`)); err == nil {
		t.Error("a page result without hasMore and nextCursor validated")
	}
}

func TestFanoutObjectOutputListsTheObjectPerHost(t *testing.T) {
	compiled := outputSchema(t, "repos.get")
	if err := compiled.Validate(instance(t, `{"items":[],"partial":false,"unreachable":[]}`)); err != nil {
		t.Errorf("an object result needs no page fields: %v", err)
	}
	if err := compiled.Validate(instance(t, `{"items":[{"host":"a","repository":"x"}],"partial":false,"unreachable":[]}`)); err == nil {
		t.Error("an incomplete repository validated")
	}
}

func TestNullableOpenAPIFieldsAcceptNullAndTheirType(t *testing.T) {
	compiled := outputSchema(t, "image.build")
	receipt := func(image string) string {
		return `{"host":"t","dryRun":true,"outcome":"built","runnerVersion":"2.330.0","image":` + image + `,"changes":[],"actor":{"type":"ssh-key","name":"k"}}`
	}
	if err := compiled.Validate(instance(t, receipt("null"))); err != nil {
		t.Errorf("null image: %v", err)
	}
	if err := compiled.Validate(instance(t, receipt(`{"reference":"r","id":"i","runnerVersion":"v","builtAt":"2026-12-16T17:55:00Z"}`))); err != nil {
		t.Errorf("an image: %v", err)
	}
	if err := compiled.Validate(instance(t, receipt(`"hangar-runner"`))); err == nil {
		t.Error("a string image validated")
	}
}
