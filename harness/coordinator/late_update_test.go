package coordinator

import (
	"testing"
	"testing/synctest"

	"github.com/viktordanov/uah-core/harness/inbox"
	"github.com/viktordanov/uah-core/harness/operation"
	"github.com/viktordanov/uah-core/harness/sessionstore"
)

// An old operation may report after cancellation, or even after the
// coordinator has already handed its result to a subsequent turn.
func TestCoordinatorDoesNotReopenSettledOperation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newStopTestRun(t, 1)
		run.start(t)
		run.input(t, stopInput(t, "stop", inbox.StopWhenIdle))
		run.update(t, 0, operation.StatusCanceled)
		if len(run.calls) != 1 {
			t.Fatalf("requests = %d, want one cancellation", len(run.calls))
		}
		assertStopResult(t, run.calls[0].request, "call-0", "canceled")
		run.update(t, 0, operation.StatusAwaiting)
		run.update(t, 0, operation.StatusCompleted)
		if got := run.store.savedOperations; len(got) != 1 || got[0].Status != operation.StatusCanceled {
			t.Errorf("a late update overwrote the outcome: %v", got)
		}
		if n := len(run.current.state.operations); n != 0 {
			t.Errorf("retained %d completed operations", n)
		}
		run.respond(t, 0, textResponse("Done."))
		run.assertStopped(t)
	})
}

func TestCoordinatorHoldsFirstResultUntilAllOperationsFinish(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		run := newStopTestRun(t, 1)
		status := run.store.items[2].Data.(sessionstore.ToolCallStatus)
		next := status.Operations[0]
		next.ID = "operation-1"
		status.Operations = append(status.Operations, next)
		status.Status.WaitingFor = append(status.Status.WaitingFor, next.ID)
		run.store.items[2].Data = status
		run.store.resume.Operations = append(run.store.resume.Operations, next)
		run.start(t)
		run.input(t, stopInput(t, "stop", inbox.StopWhenIdle))
		run.update(t, 0, operation.StatusCompleted)
		run.update(t, 0, operation.StatusCanceled)
		run.update(t, 1, operation.StatusFailed)
		if len(run.calls) != 1 {
			t.Fatalf("requests = %d, want one paired result", len(run.calls))
		}
		assertStopResult(t, run.calls[0].request, "call-0", "completed,failed")
		run.respond(t, 0, textResponse("Done."))
		run.assertStopped(t)
	})
}
