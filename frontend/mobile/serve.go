package mobileui

import (
	"context"
	"net"
	"net/http"
	"time"
)

// RunLocal starts the mobile companion's bounded local UI/API server and
// blocks until ctx is done or the server fails. cmd/ only assembles config and
// calls this function, mirroring the desktop local UI boundary.
func RunLocal(ctx context.Context, addr string, handler http.Handler, onListen func(addr string)) error {
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	if onListen != nil {
		onListen(ln.Addr().String())
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	return srv.Serve(ln)
}
