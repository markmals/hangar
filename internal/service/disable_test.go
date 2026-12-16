package service

import (
	"context"
	"net/http"
	"testing"

	"github.com/markmals/hangar/internal/api"
	"github.com/markmals/hangar/internal/state"
)

func TestDisableWithNothingAssignedDeletesTheVariableAndThenTheScaleSet(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	enabled := h.enable("markmals/ref", orion)

	receipt := h.disable("markmals/ref", markMac)

	if receipt.Outcome != "disabled" || receipt.ScaleSet != nil || receipt.Jobs != nil || receipt.Variable.Value != nil {
		t.Fatalf("receipt = %+v", receipt)
	}
	if !sameActions(receipt.Changes, "delete-variable", "delete-scale-set") {
		t.Fatalf("changes = %+v", receipt.Changes)
	}
	if h.log.index("DeleteVariable markmals/ref") > h.log.index("Delete markmals/ref") {
		t.Fatal("the scale set was deleted before the variable")
	}
	if _, found := h.gh.scaleSet("markmals/ref"); found {
		t.Fatalf("scale set %d still exists", *enabled.ScaleSet.Id)
	}
	if _, found := h.gh.variable("markmals/ref"); found {
		t.Fatal("variable still set")
	}
	if _, found := h.record("markmals/ref"); found {
		t.Fatal("repository still recorded")
	}
}

func TestDisableDrainsARunningJobAndDeletesTheScaleSetOnlyOnceNothingIsAssigned(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]
	h.deliver("markmals/ref", withStats(started("markmals/ref", 1, runner), 1, 1))
	h.gh.setStats("markmals/ref", 1, 1)

	receipt := h.disable("markmals/ref", markMac)

	if receipt.Outcome != "draining" || receipt.Jobs == nil || receipt.Jobs.Assigned != 1 || receipt.Jobs.Running != 1 {
		t.Fatalf("receipt = %+v", receipt)
	}
	if !sameActions(receipt.Changes, "delete-variable") || len(receipt.Caveats) != 1 {
		t.Fatalf("changes = %+v, caveats %v", receipt.Changes, receipt.Caveats)
	}
	if receipt.Caveats[0] != "1 assigned job still runs on the pool; the scale set is deleted when it finishes" {
		t.Fatalf("caveat = %q", receipt.Caveats[0])
	}
	if _, found := h.gh.variable("markmals/ref"); found {
		t.Fatal("variable still set while draining")
	}
	if record, _ := h.record("markmals/ref"); record.Enrollment != state.Draining {
		t.Fatalf("record = %+v", record)
	}

	// The runner exits while GitHub still counts the job as assigned, so the
	// job gets another runner and the scale set stays.
	h.engine.crash(runner)
	var replacement string
	h.eventually("another runner takes the assigned job", func() bool {
		live := h.liveFor("markmals/ref")
		if len(live) == 1 && live[0] != runner {
			replacement = live[0]
		}
		return replacement != ""
	})
	h.svc.checkDrains(context.Background())
	if _, found := h.gh.scaleSet("markmals/ref"); !found {
		t.Fatal("scale set deleted while a job was still assigned")
	}

	h.gh.setStats("markmals/ref", 0, 0)
	h.deliver("markmals/ref", withStats(completed("markmals/ref", 1, replacement, "succeeded"), 0, 0))

	h.eventually("the drain finishes", func() bool {
		_, found := h.gh.scaleSet("markmals/ref")
		return !found
	})
	if _, found := h.record("markmals/ref"); found {
		t.Fatal("repository still recorded after the drain")
	}
	if h.log.index("exit "+replacement) > h.log.lastIndex("Delete markmals/ref") {
		t.Fatal("scale set deleted before the runner exited")
	}
	var got api.Repository
	h.ok(http.MethodGet, "/v1/repos/markmals/ref", orion, nil, &got)
	if got.Enrollment != "not-enrolled" {
		t.Fatalf("enrollment = %s", got.Enrollment)
	}
}

func TestADrainKeepsAPendingOfferAndFinishesOnlyAfterItsJob(t *testing.T) {
	h := newTestHarness(t, oneSlot)
	h.start()
	h.enable("markmals/ref", orion)
	h.enable("markmals/trove", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	refRunner := h.waitLive("markmals/ref", 1)[0]
	// GitHub counts trove's job assigned once it is acquired.
	h.gh.setStats("markmals/trove", 1, 0)
	h.deliver("markmals/trove", available("markmals/trove", 7))
	opens := len(h.gh.callsOfRepository("OpenSession", "markmals/trove"))

	receipt := h.disable("markmals/trove", markMac)

	if receipt.Outcome != "draining" {
		t.Fatalf("receipt = %+v", receipt)
	}
	if reopened := len(h.gh.callsOfRepository("OpenSession", "markmals/trove")); reopened != opens {
		t.Fatalf("OpenSession calls for markmals/trove = %d, want %d: the drain reopened a session with an offer pending", reopened, opens)
	}

	h.deliver("markmals/ref", withStats(completed("markmals/ref", 1, refRunner, "succeeded"), 0, 0))
	h.eventually("the pending offer is acquired once ref's slot frees", func() bool {
		_, found := h.job("markmals/trove", 7)
		return found
	})
	h.deliver("markmals/trove", assignment("markmals/trove", 1, 7))
	runner := h.waitLive("markmals/trove", 1)[0]
	h.svc.checkDrains(context.Background())
	if _, found := h.gh.scaleSet("markmals/trove"); !found {
		t.Fatal("scale set deleted while the pending job's runner lived")
	}

	h.deliver("markmals/trove", withStats(completed("markmals/trove", 7, runner, "succeeded"), 0, 0))
	h.slotsSettled()
	h.svc.checkDrains(context.Background())
	if _, found := h.gh.scaleSet("markmals/trove"); !found {
		t.Fatal("scale set deleted while GitHub's fresh statistics still counted the job as assigned")
	}

	h.gh.setStats("markmals/trove", 0, 0)
	h.deliver("markmals/trove", statistics(0, 0))
	for _, live := range h.liveFor("markmals/trove") {
		h.engine.crash(live)
	}
	h.slotsSettled()
	h.svc.checkDrains(context.Background())
	if _, found := h.gh.scaleSet("markmals/trove"); found {
		t.Fatal("scale set not deleted once nothing was assigned")
	}
	if _, found := h.record("markmals/trove"); found {
		t.Fatal("repository still recorded after the drain")
	}
}

func TestADrainFinishesFromFreshStatisticsWithoutReopeningTheSession(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 1))
	runner := h.waitLive("markmals/ref", 1)[0]
	h.deliver("markmals/ref", withStats(started("markmals/ref", 1, runner), 1, 1))
	h.gh.setStats("markmals/ref", 1, 1)
	if receipt := h.disable("markmals/ref", orion); receipt.Outcome != "draining" {
		t.Fatalf("disable outcome = %s", receipt.Outcome)
	}
	opens := len(h.gh.callsOfRepository("OpenSession", "markmals/ref"))

	// The job completes; GitHub's scale set still counts it assigned.
	h.gh.setStats("markmals/ref", 1, 0)
	h.deliver("markmals/ref", withStats(completed("markmals/ref", 1, runner, "succeeded"), 0, 0))
	h.slotsSettled()
	h.svc.checkDrains(context.Background())
	if _, found := h.gh.scaleSet("markmals/ref"); !found {
		t.Fatal("scale set deleted while GitHub's fresh statistics counted a job assigned")
	}

	h.gh.setStats("markmals/ref", 0, 0)
	h.svc.checkDrains(context.Background())

	if _, found := h.gh.scaleSet("markmals/ref"); found {
		t.Fatal("scale set not deleted once GitHub's fresh statistics counted nothing assigned")
	}
	if _, found := h.record("markmals/ref"); found {
		t.Fatal("repository still recorded after the drain")
	}
	if reopened := len(h.gh.callsOfRepository("OpenSession", "markmals/ref")); reopened != opens || h.gh.openSessions("markmals/ref") != 0 {
		t.Fatalf("OpenSession calls = %d (want %d), %d sessions open", reopened, opens, h.gh.openSessions("markmals/ref"))
	}
}

func TestDisableLeavesAVariableHangarDidNotSet(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	h.gh.variables["markmals/ref"]["LINUX_RUNNER"] = "ubuntu-24.04"

	receipt := h.disable("markmals/ref", orion)

	if value, _ := h.gh.variable("markmals/ref"); value != "ubuntu-24.04" {
		t.Fatalf("variable = %q", value)
	}
	if receipt.Variable.Value == nil || *receipt.Variable.Value != "ubuntu-24.04" || len(receipt.Caveats) != 1 {
		t.Fatalf("receipt = %+v", receipt)
	}
	if !sameActions(receipt.Changes, "delete-scale-set") {
		t.Fatalf("changes = %+v", receipt.Changes)
	}
}

func TestDisableOfARepositoryTheAppCannotSeeAndHangarNeverEnrolledIsNotFound(t *testing.T) {
	h := newTestHarness(t)
	h.start()

	failed := h.fail(http.MethodPost, "/v1/repos/markmals/ghost/disable", orion, nil, "NOT_FOUND", http.StatusNotFound)

	if failed.Details["repository"] != "markmals/ghost" {
		t.Fatalf("details = %v", failed.Details)
	}
}

func TestDisableDryRunPredictsTheDrainFromFreshStatistics(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/trove", orion)
	h.enable("markmals/ref", orion)
	// trove's two jobs take both slots, so ref gets no runner.
	h.deliver("markmals/trove", assignment("markmals/trove", 2, 1, 2))
	h.waitLive("markmals/trove", 2)
	// ref's last message counts a job that GitHub has since withdrawn;
	// GitHub's scale set counts nothing assigned.
	h.deliver("markmals/ref", assignment("markmals/ref", 1, 3))
	h.slotsSettled()
	h.gh.setStats("markmals/ref", 0, 0)

	var receipt api.DisableReceipt
	h.ok(http.MethodPost, "/v1/repos/markmals/ref/disable?dryRun=true", orion, nil, &receipt)
	if receipt.Outcome != "disabled" || !sameActions(receipt.Changes, "delete-variable", "delete-scale-set") {
		t.Fatalf("dry run predicted %s %+v; a real disable deletes the scale set at once", receipt.Outcome, receipt.Changes)
	}

	h.gh.setStats("markmals/ref", 1, 0)
	h.ok(http.MethodPost, "/v1/repos/markmals/ref/disable?dryRun=true", orion, nil, &receipt)
	if receipt.Outcome != "draining" {
		t.Fatalf("dry run predicted %s while GitHub counts a job assigned", receipt.Outcome)
	}
}

func TestDisableDryRunReportsTheChangesAndMakesNone(t *testing.T) {
	h := newTestHarness(t)
	h.start()
	h.enable("markmals/ref", orion)
	before := len(h.gh.mutations())

	var receipt api.DisableReceipt
	h.ok(http.MethodPost, "/v1/repos/markmals/ref/disable?dryRun=true", orion, nil, &receipt)

	if !receipt.DryRun || receipt.Outcome != "disabled" || !sameActions(receipt.Changes, "delete-variable", "delete-scale-set") {
		t.Fatalf("receipt = %+v", receipt)
	}
	if after := len(h.gh.mutations()); after != before {
		t.Fatalf("dry run changed GitHub: %+v", h.gh.mutations()[before:])
	}
	if record, _ := h.record("markmals/ref"); record.Enrollment != state.Enabled {
		t.Fatalf("record = %+v", record)
	}
}
