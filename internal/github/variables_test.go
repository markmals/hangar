package github

import (
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"testing"
)

// fakeVariables serves one repository's Actions variables.
type fakeVariables struct {
	mu       sync.Mutex
	values   map[string]string
	requests []string
}

func serveVariables(gh *fakeGitHub, values map[string]string) *fakeVariables {
	vars := &fakeVariables{values: values}
	const one = "/repos/markmals/trove/actions/variables/{name}"
	gh.handle("GET "+one, vars.locked(func(w http.ResponseWriter, r *http.Request) {
		value, ok := vars.values[r.PathValue("name")]
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"name": r.PathValue("name"), "value": value})
	}))
	gh.handle("PATCH "+one, vars.locked(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := vars.values[r.PathValue("name")]; !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		vars.values[r.PathValue("name")] = decodeVariable(r).Value
		w.WriteHeader(http.StatusNoContent)
	}))
	gh.handle("POST /repos/markmals/trove/actions/variables", vars.locked(func(w http.ResponseWriter, r *http.Request) {
		v := decodeVariable(r)
		if _, ok := vars.values[v.Name]; ok {
			writeJSON(w, http.StatusConflict, map[string]string{"message": "Already exists"})
			return
		}
		vars.values[v.Name] = v.Value
		writeJSON(w, http.StatusCreated, map[string]string{})
	}))
	gh.handle("DELETE "+one, vars.locked(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := vars.values[r.PathValue("name")]; !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		delete(vars.values, r.PathValue("name"))
		w.WriteHeader(http.StatusNoContent)
	}))
	return vars
}

func (v *fakeVariables) locked(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		v.mu.Lock()
		defer v.mu.Unlock()
		v.requests = append(v.requests, r.Method)
		handler(w, r)
	}
}

func (v *fakeVariables) state() (map[string]string, []string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.values, v.requests
}

func decodeVariable(r *http.Request) (v struct{ Name, Value string }) {
	_ = json.NewDecoder(r.Body).Decode(&v)
	return v
}

func TestGetVariableReadsASetVariable(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	serveVariables(gh, map[string]string{"LINUX_RUNNER": "tangerine"})

	value, found, err := gh.client(t).GetVariable(t.Context(), "markmals", "trove", "LINUX_RUNNER")

	if err != nil || !found || value != "tangerine" {
		t.Errorf("GetVariable = %q, %v, %v; want tangerine, true, nil", value, found, err)
	}
}

func TestGetVariableReportsAnUnsetVariableAsNotFound(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	serveVariables(gh, map[string]string{})

	value, found, err := gh.client(t).GetVariable(t.Context(), "markmals", "trove", "LINUX_RUNNER")

	if err != nil || found || value != "" {
		t.Errorf("GetVariable = %q, %v, %v; want \"\", false, nil", value, found, err)
	}
}

func TestSetVariableUpdatesAnExistingVariable(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	vars := serveVariables(gh, map[string]string{"LINUX_RUNNER": "ubuntu-latest"})

	if err := gh.client(t).SetVariable(t.Context(), "markmals", "trove", "LINUX_RUNNER", "tangerine"); err != nil {
		t.Fatal(err)
	}

	values, requests := vars.state()
	if values["LINUX_RUNNER"] != "tangerine" {
		t.Errorf("LINUX_RUNNER = %q, want tangerine", values["LINUX_RUNNER"])
	}
	if !slices.Equal(requests, []string{http.MethodPatch}) {
		t.Errorf("requests = %v, want one PATCH", requests)
	}
}

func TestSetVariableCreatesAMissingVariable(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	vars := serveVariables(gh, map[string]string{})

	if err := gh.client(t).SetVariable(t.Context(), "markmals", "trove", "LINUX_RUNNER", "tangerine"); err != nil {
		t.Fatal(err)
	}

	if values, _ := vars.state(); values["LINUX_RUNNER"] != "tangerine" {
		t.Errorf("LINUX_RUNNER = %q, want tangerine", values["LINUX_RUNNER"])
	}
}

func TestDeleteVariableRemovesIt(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	vars := serveVariables(gh, map[string]string{"LINUX_RUNNER": "tangerine"})

	if err := gh.client(t).DeleteVariable(t.Context(), "markmals", "trove", "LINUX_RUNNER"); err != nil {
		t.Fatal(err)
	}

	if values, _ := vars.state(); len(values) != 0 {
		t.Errorf("variables = %v, want none", values)
	}
}

func TestDeletingAnUnsetVariableSucceeds(t *testing.T) {
	gh := newFakeGitHub(t, newTestClock())
	serveVariables(gh, map[string]string{})

	if err := gh.client(t).DeleteVariable(t.Context(), "markmals", "trove", "LINUX_RUNNER"); err != nil {
		t.Errorf("DeleteVariable of an unset variable = %v, want nil", err)
	}
}
