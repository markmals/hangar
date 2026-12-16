package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/github"
	"github.com/markmals/hangar/internal/state"
)

func changeActions(changes []api.Change) []api.ChangeAction {
	actions := []api.ChangeAction{}
	for _, change := range changes {
		actions = append(actions, change.Action)
	}
	return actions
}

func sameActions(got []api.Change, want ...api.ChangeAction) bool {
	actions := changeActions(got)
	if len(actions) != len(want) {
		return false
	}
	for i := range want {
		if actions[i] != want[i] {
			return false
		}
	}
	return true
}

func (h *harness) requireNothingChanged(repository string) {
	h.t.Helper()
	if mutations := h.gh.mutations(); len(mutations) > 0 {
		h.t.Fatalf("GitHub changed: %+v", mutations)
	}
	if _, found := h.record(repository); found {
		h.t.Fatalf("%s was recorded", repository)
	}
	changes, err := h.store.Changes(context.Background())
	if err != nil || len(changes) > 0 {
		h.t.Fatalf("changes recorded: %+v, %v", changes, err)
	}
}

func TestEnableRefusesRepositoriesThatAreNotPrivateOrVisibleAndChangesNothing(t *testing.T) {
	cases := []struct {
		repository string
		code       api.ErrorCode
		status     int
		reason     string
	}{
		{"markmals/site", "PRECONDITION_FAILED", http.StatusPreconditionFailed, "public"},
		{"markmals/corp", "PRECONDITION_FAILED", http.StatusPreconditionFailed, "public"},
		{"markmals/old", "PRECONDITION_FAILED", http.StatusPreconditionFailed, "archived"},
		{"markmals/ghost", "NOT_FOUND", http.StatusNotFound, ""},
	}
	for _, c := range cases {
		t.Run(c.repository, func(t *testing.T) {
			h := newTestHarness(t)
			h.gh.addRepo("markmals", "corp", "internal", false)
			h.start()

			failed := h.fail(http.MethodPost, "/v1/repos/"+c.repository+"/enable", orion, nil, c.code, c.status)

			if failed.Details["repository"] != c.repository {
				t.Fatalf("details = %v, want repository %s", failed.Details, c.repository)
			}
			if c.reason != "" && failed.Details["reason"] != c.reason {
				t.Fatalf("details = %v, want reason %s", failed.Details, c.reason)
			}
			h.requireNothingChanged(c.repository)
		})
	}
}

func TestEnableRefusesAVariableSetToAnotherValueAndLeavesIt(t *testing.T) {
	h := newTestHarness(t)
	h.gh.variables["markmals/ref"] = map[string]string{"LINUX_RUNNER": "ubuntu-24.04"}
	h.start()

	failed := h.fail(http.MethodPost, "/v1/repos/markmals/ref/enable", orion, nil, "CONFLICT", http.StatusConflict)

	if failed.Details["variable"] != "LINUX_RUNNER" || failed.Details["value"] != "ubuntu-24.04" {
		t.Fatalf("details = %v", failed.Details)
	}
	if value, _ := h.gh.variable("markmals/ref"); value != "ubuntu-24.04" {
		t.Fatalf("variable = %q", value)
	}
	h.requireNothingChanged("markmals/ref")
}

func TestEnableCreatesTheScaleSetOpensItsSessionAndSetsTheVariable(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	receipt := h.enable("markmals/ref", markMac)

	if receipt.Outcome != "enabled" || receipt.DryRun || receipt.Target != "markmals/ref" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if !sameActions(receipt.Changes, "create-scale-set", "open-session", "set-variable") {
		t.Fatalf("changes = %+v", receipt.Changes)
	}
	if receipt.Changes[2].Detail != "set LINUX_RUNNER=tangerine; .github/workflows/ci.yml reads it" {
		t.Fatalf("set-variable detail = %q", receipt.Changes[2].Detail)
	}
	set, found := h.gh.scaleSet("markmals/ref")
	if !found || receipt.ScaleSet.Id == nil || *receipt.ScaleSet.Id != set.ID || receipt.ScaleSet.Name != "tangerine" {
		t.Fatalf("scale set = %+v, receipt %+v", set, receipt.ScaleSet)
	}
	if value, _ := h.gh.variable("markmals/ref"); value != "tangerine" || receipt.Variable.Value == nil || *receipt.Variable.Value != "tangerine" {
		t.Fatalf("variable = %q, receipt %+v", value, receipt.Variable)
	}
	if len(receipt.Caveats) != 0 {
		t.Fatalf("caveats = %v", receipt.Caveats)
	}
	record, found := h.record("markmals/ref")
	if !found || record.Enrollment != state.Enabled || record.ScaleSetID != set.ID || record.Actor != markMac {
		t.Fatalf("record = %+v, %v", record, found)
	}
	h.waitPolling("markmals/ref", 2)
}

func TestEnableAdoptsAScaleSetHangarHasNoRecordOfAsAlreadyEnabled(t *testing.T) {
	h := newTestHarness(t)
	existing, _ := h.gh.Create(context.Background(), "markmals/ref", "tangerine")
	h.start()

	receipt := h.enable("markmals/ref", orion)

	if receipt.Outcome != "already-enabled" {
		t.Fatalf("outcome = %s", receipt.Outcome)
	}
	if !sameActions(receipt.Changes, "adopt-scale-set", "open-session", "set-variable") {
		t.Fatalf("changes = %+v", receipt.Changes)
	}
	if h.gh.count("Create") != 1 || *receipt.ScaleSet.Id != existing.ID {
		t.Fatalf("Create calls = %d, scale set %+v", h.gh.count("Create"), receipt.ScaleSet)
	}
	if record, found := h.record("markmals/ref"); !found || record.ScaleSetID != existing.ID {
		t.Fatalf("record = %+v, %v", record, found)
	}
}

func TestRepeatingEnableAndDisableChangesNothing(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	before := len(h.gh.mutations())

	again := h.enable("markmals/ref", orion)

	if again.Outcome != "already-enabled" || len(again.Changes) != 0 {
		t.Fatalf("repeated enable = %+v", again)
	}
	if after := len(h.gh.mutations()); after != before {
		t.Fatalf("repeated enable changed GitHub: %+v", h.gh.mutations()[before:])
	}

	h.disable("markmals/ref", orion)
	before = len(h.gh.mutations())
	repeated := h.disable("markmals/ref", orion)

	if repeated.Outcome != "disabled" || len(repeated.Changes) != 0 || repeated.ScaleSet != nil {
		t.Fatalf("repeated disable = %+v", repeated)
	}
	if after := len(h.gh.mutations()); after != before {
		t.Fatalf("repeated disable changed GitHub: %+v", h.gh.mutations()[before:])
	}
}

func TestEnableDryRunReportsTheChangesAndMakesNone(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	var receipt api.EnableReceipt
	h.ok(http.MethodPost, "/v1/repos/markmals/ref/enable?dryRun=true", orion, nil, &receipt)

	if !receipt.DryRun || receipt.Outcome != "enabled" || receipt.ScaleSet.Id != nil {
		t.Fatalf("receipt = %+v", receipt)
	}
	if !sameActions(receipt.Changes, "create-scale-set", "open-session", "set-variable") {
		t.Fatalf("changes = %+v", receipt.Changes)
	}
	h.requireNothingChanged("markmals/ref")
}

func TestEnableDryRunOfAnUnrecordedScaleSetReportsItsID(t *testing.T) {
	h := newTestHarness(t)
	existing, _ := h.gh.Create(context.Background(), "markmals/ref", "tangerine")
	h.gh.calls = nil
	h.start()

	var receipt api.EnableReceipt
	h.ok(http.MethodPost, "/v1/repos/markmals/ref/enable?dryRun=true", orion, nil, &receipt)

	if receipt.Outcome != "already-enabled" || receipt.ScaleSet.Id == nil || *receipt.ScaleSet.Id != existing.ID {
		t.Fatalf("receipt = %+v", receipt)
	}
	h.requireNothingChanged("markmals/ref")
}

func TestEnableWarnsWhenNoWorkflowReadsTheVariable(t *testing.T) {
	h := newTestHarness(t)
	h.gh.workflows["markmals/trove"] = []github.WorkflowFile{{Path: ".github/workflows/ci.yml", HardcodedLabels: []string{"ubuntu-latest"}}}
	h.start()

	receipt := h.enable("markmals/trove", orion)

	want := "no workflow reads LINUX_RUNNER yet; repos list shows which files name ubuntu-latest"
	if len(receipt.Caveats) != 1 || receipt.Caveats[0] != want {
		t.Fatalf("caveats = %v", receipt.Caveats)
	}
	if receipt.Changes[2].Detail != "set LINUX_RUNNER=tangerine" {
		t.Fatalf("set-variable detail = %q", receipt.Changes[2].Detail)
	}
}

func TestASessionLoopEnableReplacesHandsItsPendingOffersOn(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", available("markmals/ref", 1, 2))
	h.settle("markmals/ref")
	h.gh.mu.Lock()
	h.gh.nextID++
	h.gh.scaleSets["markmals/ref"] = github.ScaleSet{ID: h.gh.nextID, Name: "tangerine"}
	h.gh.mu.Unlock()

	receipt := h.enable("markmals/ref", orion)

	if !sameActions(receipt.Changes, "open-session") {
		t.Fatalf("changes = %+v, want the loop replaced", receipt.Changes)
	}
	h.eventually("the new loop acquires the pending offer", func() bool { return h.gh.count("AcquireJobs") == 2 })
	if acquisitions := h.gh.callsOf("AcquireJobs"); acquisitions[0].Detail != "[1]" || acquisitions[1].Detail != "[2]" {
		t.Fatalf("AcquireJobs = %+v", acquisitions)
	}
}

func TestEnablingADrainingRepositorySetsTheVariableAgainAndKeepsItsScaleSet(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	first := h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	h.waitLive("markmals/ref", 1)
	h.gh.setStats("markmals/ref", 1, 1)
	if receipt := h.disable("markmals/ref", orion); receipt.Outcome != "draining" {
		t.Fatalf("disable outcome = %s", receipt.Outcome)
	}

	receipt := h.enable("markmals/ref", orion)

	if receipt.Outcome != "enabled" || !sameActions(receipt.Changes, "set-variable") {
		t.Fatalf("receipt = %+v", receipt)
	}
	if *receipt.ScaleSet.Id != *first.ScaleSet.Id || h.gh.count("Create") != 1 {
		t.Fatalf("scale set = %+v, Create calls %d", receipt.ScaleSet, h.gh.count("Create"))
	}
	if record, _ := h.record("markmals/ref"); record.Enrollment != state.Enabled {
		t.Fatalf("record = %+v", record)
	}
}
