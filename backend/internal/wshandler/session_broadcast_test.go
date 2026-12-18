package wshandler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestConcurrentAudioAndTranscriptsUseOneWriterPerSocket(t *testing.T) {
	connections := make(chan *websocket.Conn, 2)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		connections <- conn
		<-release
	}))
	defer srv.Close()
	defer close(release)
	primary := dialWS(t, srv.URL)
	defer primary.Close()
	serverPrimary := <-connections
	monitor := dialWS(t, srv.URL)
	defer monitor.Close()
	serverMonitor := <-connections
	session := NewCallSession("web_sim_api_parallel", serverPrimary, zap.NewNop())
	session.AddMonitor(serverMonitor)
	const turns = 50
	type readResult struct {
		count int
		err   error
	}
	results := make(chan readResult, 2)
	for _, conn := range []*websocket.Conn{primary, monitor} {
		go func(c *websocket.Conn) {
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
			for i := 0; i < 2*turns; i++ {
				if _, _, err := c.ReadMessage(); err != nil {
					results <- readResult{i, err}
					return
				}
			}
			results <- readResult{count: 2 * turns}
		}(conn)
	}
	var writers sync.WaitGroup
	writers.Add(3)
	go func() {
		defer writers.Done()
		for i := 0; i < turns; i++ {
			session.BroadcastAudio("user", strings.Repeat("A", 8192), "pcm16_8k")
		}
	}()
	go func() {
		defer writers.Done()
		for i := 0; i < turns; i++ {
			session.BroadcastTranscript("agent", "Concurrent transcript")
		}
	}()
	go func() {
		defer writers.Done()
		for i := 0; i < turns; i++ {
			_ = session.SendText([]byte(`{"event":"media","media":{"payload":"AAAA"}}`))
		}
	}()
	writers.Wait()
	for i := 0; i < 2; i++ {
		result := <-results
		require.NoError(t, result.err)
		require.Equal(t, 2*turns, result.count)
	}
}
