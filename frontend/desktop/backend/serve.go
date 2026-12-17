package desktop

import (
	"context"
	"net"
	"net/http"
	"time"
)

// RunLocal starts the local UI server and blocks until ctx is done or the
// server fails. cmd/ only assembles config and calls this function.
func RunLocal(ctx context.Context, addr string, handler http.Handler) error {
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	return srv.Serve(ln)
}
