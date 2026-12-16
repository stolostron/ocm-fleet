package scripted_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/addon/scripted"
	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

func TestAgent_ObserverContextAndReportError(t *testing.T) {
	for _, operation := range []string{"delivery", "removal"} {
		t.Run(operation, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				probe := newAttemptProbe()
				observer := &attemptObserver{
					attempts: map[domain.DeliveryID]*attemptProbe{"first": probe},
					enrich: func(ctx context.Context) context.Context {
						return context.WithValue(ctx, attemptContextKey{}, "first")
					},
				}
				reportErr := errors.New("result report failed")
				reporter := &contextErrorReporter{DeliveryReporter: newChannelReporter(), err: reportErr}
				agent := newTestAgent(t, reporter, nopInventory{}, scripted.WithObserver(observer))
				dispatch := agent.Deliver
				if operation == "removal" {
					dispatch = agent.Remove
				}
				_, raw := wrapSpec(t, json.RawMessage(`{}`))
				manifests := []domain.Manifest{{ManifestType: scripted.ManagedManifestType, Raw: raw}}
				if err := dispatch(t.Context(), scriptedTarget(), "first", manifests, domain.DeliveryAuth{}, nil, 1); err != nil {
					t.Fatalf("dispatch: %v", err)
				}
				// An uncommitted result stays with the worker until shutdown.
				time.Sleep(time.Minute)
				synctest.Wait()
				if len(probe.errors) != 0 {
					t.Fatalf("gave up before shutdown: %v", probe.errors)
				}
				if err := agent.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				probe.waitEnded(t)
				if len(probe.errors) != 1 || !errors.Is(probe.errors[0], reportErr) {
					t.Fatalf("probe errors = %v, want result reporting error", probe.errors)
				}
			})
		})
	}
}

type attemptContextKey struct{}

type lostAckReporter struct{ *channelReporter }

func (r lostAckReporter) ReportEvent(context.Context, domain.DeliveryID, domain.Generation, domain.DeliveryEvent) error {
	return errors.New("failed to signal acknowledgement")
}

func TestAgent_ReportsCompletionEvenIfAckSignalFailed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := lostAckReporter{newChannelReporter()}
		agent := newTestAgent(t, r, nopInventory{})
		_, raw := wrapSpec(t, json.RawMessage(`{}`))
		manifests := []domain.Manifest{{ManifestType: scripted.ManagedManifestType, Raw: raw}}
		if err := agent.Deliver(t.Context(), scriptedTarget(), "first", manifests, domain.DeliveryAuth{}, nil, 1); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		select {
		case result := <-r.done:
			if result.State != domain.DeliveryStateDelivered {
				t.Fatalf("outcome after ACK failure: %+v", result)
			}
		default:
			t.Fatal("lost the result when the ACK signal failed")
		}
	})
}

// contextErrorReporter requires the observer-enriched context and simulates a
// failed terminal report after a successfully reported acknowledgement.
type contextErrorReporter struct {
	domain.DeliveryReporter
	err error
}

func (r *contextErrorReporter) ReportEvent(ctx context.Context, id domain.DeliveryID, generation domain.Generation, event domain.DeliveryEvent) error {
	if ctx.Value(attemptContextKey{}) != "first" {
		return errors.New("event report lost observer context")
	}
	return r.DeliveryReporter.ReportEvent(ctx, id, generation, event)
}

func (r *contextErrorReporter) ReportResult(ctx context.Context, _ domain.DeliveryID, _ domain.Generation, _ domain.DeliveryResult) error {
	if ctx.Value(attemptContextKey{}) != "first" {
		return errors.New("result report lost observer context")
	}
	return r.err
}
