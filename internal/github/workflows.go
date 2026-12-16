package github

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/markmals/hangar/internal/failure"
)

// hostedLinuxPrefix starts every GitHub-hosted Linux label.
const hostedLinuxPrefix = "ubuntu-"

func (r *rest) Workflows(ctx context.Context, owner, name, variable string) ([]WorkflowFile, error) {
	target := r.url("repos", owner, name, "contents", ".github", "workflows")
	reply, err := r.send(ctx, http.MethodGet, target, jsonMedia, nil)
	if err != nil {
		return nil, err
	}
	if reply.status == http.StatusNotFound {
		return nil, nil
	}
	if !reply.ok() {
		return nil, r.fail(reply, owner+"/"+name)
	}
	var entries []struct {
		Name string `json:"name"`
		Path string `json:"path"`
		Type string `json:"type"`
	}
	if err := decode(reply, http.MethodGet, target, &entries); err != nil {
		return nil, err
	}
	reads := variableReference(variable)
	var files []WorkflowFile
	for _, entry := range entries {
		if entry.Type != "file" || !(strings.HasSuffix(entry.Name, ".yml") || strings.HasSuffix(entry.Name, ".yaml")) {
			continue
		}
		content, err := r.fileContent(ctx, owner, name, entry.Path)
		if err != nil {
			return nil, err
		}
		if file := classifyWorkflow(entry.Path, content, reads); file.ReadsVariable || len(file.HardcodedLabels) > 0 {
			files = append(files, file)
		}
	}
	slices.SortFunc(files, func(a, b WorkflowFile) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

func (r *rest) WorkflowName(ctx context.Context, owner, name, path string) (string, error) {
	content, err := r.fileContent(ctx, owner, name, path)
	if err != nil {
		return "", err
	}
	var workflow struct {
		Name string `yaml:"name"`
	}
	if yaml.Unmarshal(content, &workflow) != nil || workflow.Name == "" {
		return path, nil
	}
	return workflow.Name, nil
}

// fileContent is the file at path on the repository's default branch.
func (r *rest) fileContent(ctx context.Context, owner, name, path string) ([]byte, error) {
	segments := append([]string{"repos", owner, name, "contents"}, strings.Split(path, "/")...)
	reply, err := r.send(ctx, http.MethodGet, r.url(segments...), rawMedia, nil)
	if err != nil {
		return nil, err
	}
	if reply.status == http.StatusNotFound {
		return nil, failure.New(failure.NotFound, "%s/%s has no %s on its default branch", owner, name, path).
			With("repository", owner+"/"+name).With("path", path)
	}
	if !reply.ok() {
		return nil, r.fail(reply, owner+"/"+name)
	}
	return reply.body, nil
}

// variableReference matches an expression reading the variable. Expression
// property names are case-insensitive, as are variable names.
func variableReference(variable string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\bvars\.` + regexp.QuoteMeta(variable) + `\b`)
}

// classifyWorkflow reports whether the workflow reads the variable and which
// GitHub-hosted Linux labels its jobs name literally in runs-on.
func classifyWorkflow(path string, content []byte, reads *regexp.Regexp) WorkflowFile {
	return WorkflowFile{Path: path, ReadsVariable: reads.Match(content), HardcodedLabels: hostedLinuxLabels(content)}
}

func hostedLinuxLabels(content []byte) []string {
	var workflow struct {
		Jobs map[string]struct {
			RunsOn any `yaml:"runs-on"`
		} `yaml:"jobs"`
	}
	// A file that is not YAML names no runner: GitHub cannot run it either.
	if yaml.Unmarshal(content, &workflow) != nil {
		return nil
	}
	var labels []string
	for _, job := range workflow.Jobs {
		for _, label := range literalLabels(job.RunsOn) {
			if strings.HasPrefix(label, hostedLinuxPrefix) && !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
		}
	}
	slices.Sort(labels)
	return labels
}

// literalLabels are the labels runs-on names without an expression; a
// string or a list of strings.
func literalLabels(runsOn any) []string {
	var values []any
	switch v := runsOn.(type) {
	case string:
		values = []any{v}
	case []any:
		values = v
	}
	var labels []string
	for _, value := range values {
		if label, ok := value.(string); ok && !strings.Contains(label, "${{") {
			labels = append(labels, label)
		}
	}
	return labels
}
