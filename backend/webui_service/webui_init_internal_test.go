package webui_service

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A request that outlasts the grace time is canceled and may still clean up, e.g. undo a
// half-created subscriber. Before, the process exited in the middle of it.
func TestStopServerLetsCanceledRequestsCleanUp(t *testing.T) {
	reqCtx, cancelReqs := context.WithCancel(context.Background())
	started, undone := make(chan struct{}), make(chan struct{})
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		time.Sleep(20 * time.Millisecond) // the undo
		close(undone)
	}))
	srv.Config.BaseContext = func(net.Listener) context.Context { return reqCtx }
	srv.Start()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		if resp, derr := http.DefaultClient.Do(req); derr == nil {
			if cerr := resp.Body.Close(); cerr != nil {
				t.Errorf("close: %v", cerr)
			}
		}
	}()
	<-started

	if err = stopServer(srv.Config, cancelReqs, 10*time.Millisecond, 5*time.Second); err != nil {
		t.Fatalf("stopServer: %v", err)
	}
	select {
	case <-undone:
	default:
		t.Error("stopServer returned before the request had cleaned up")
	}
}
