package wshandler

import (
	"context"
	"time"

	"github.com/gorilla/websocket"
)

func (h *Handler) userSessionValid(ctx context.Context, id, version int64) bool {
	return h.db == nil || h.db.UserSessionValid(ctx, id, version)
}

func (h *Handler) watchUserSocket(parent context.Context, conn *websocket.Conn, orgID, id, version int64) context.CancelFunc {
	ctx, cancel := context.WithCancel(parent)
	if h.db == nil {
		return cancel
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				suspended, err := h.db.IsOrganizationSuspended(ctx, orgID)
				if err != nil || suspended || !h.userSessionValid(ctx, id, version) {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	return cancel
}
