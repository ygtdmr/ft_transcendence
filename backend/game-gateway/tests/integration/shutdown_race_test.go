package integration_test

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestShutdownWhileHandshakesAreInFlight checks that closing the sockets while handshakes are
// still being served is safe.
//
// Parameters:
//
//   - t: Go test runner used for assertions and failure reporting.
//
// Flow:
//
//  1. Start a gateway that accepts room sockets.
//  2. In each of many rounds, open several handshakes at once and call CloseSockets (which
//     waits for the socket goroutines) while they are being served.
//  3. Close whatever sockets opened.
//
// Expected output:
//
//   - No panic and no goroutine left waiting: every CloseSockets returns within its limit.
//   - Under the race detector, no data race. A socket goroutine added while Wait is starting
//     used to race with it (a WaitGroup's first Add must happen before Wait). What a client sees
//     does not tell the two apart, so this test is only meaningful with -race.
func TestShutdownWhileHandshakesAreInFlight(t *testing.T) {
	h := newHarness(t, true)
	dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second}
	header := http.Header{"Origin": {publicOrigin}, "Cookie": {"ft_session=valid-a"}}
	url := wsURL(h.public.URL, strconv.Itoa(roomOpen))

	for round := 0; round < 100; round++ {
		var dials sync.WaitGroup
		for i := 0; i < 4; i++ {
			dials.Add(1)
			go func() {
				defer dials.Done()
				// Opened, refused (503) or closed with 1001: all are correct during a shutdown.
				if conn, _, err := dialer.Dial(url, header); err == nil {
					_ = conn.Close()
				}
			}()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := h.gateway.CloseSockets(ctx); err != nil {
			cancel()
			t.Fatalf("round %d: CloseSockets did not finish: %v", round, err)
		}
		cancel()
		dials.Wait()
	}
}
