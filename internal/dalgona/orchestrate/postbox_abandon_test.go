package orchestrate

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
)

func TestPostboxAbandonedPostNeverReachesRecipient(t *testing.T) {
	synctest.Test(t, checkAbandonedPost)
}

func checkAbandonedPost(t *testing.T) {
	pause := &pausedReceive{entered: make(chan struct{}), resume: make(chan struct{})}
	fx := deliveryFixture(t, pause)
	target := fx.startChildEndpoint(t, fx.idA, "run", "target")
	first := fx.startChildEndpoint(t, fx.idA, "run", "first")
	late := bindSender(t, fx.svc, fx.startChildEndpoint(t, fx.idA, "run", "late").ID())
	firstRequest := PostboxRequest{OperationID: "first", To: "target", Text: "delivered"}
	received := pause.post(t, fx, routedPost{ctx: context.Background(), senderID: first.ID(), request: firstRequest})
	ctx, cancel := context.WithCancel(context.Background())
	abandoned := make(chan error, 1)
	go func() {
		_, err := late.Post(ctx, PostboxRequest{OperationID: "late", To: "target", Text: "abandoned"})
		abandoned <- err
	}()
	synctest.Wait()
	cancel()
	if err := <-abandoned; !errors.Is(err, context.Canceled) {
		t.Fatalf("abandoned post = %v, want context.Canceled", err)
	}
	close(pause.resume)
	if err := <-received; err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	snapshot, err := target.MailSnapshot(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Pending) != 1 || snapshot.Pending[0].Text != firstRequest.Text {
		t.Errorf("pending mail = %+v, want only %q", snapshot.Pending, firstRequest.Text)
	}
}
