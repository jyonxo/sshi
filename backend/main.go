// NAS SSH Console backend for UGOS Pro.
//
// The UGOS gateway authenticates the user and forwards /api/* to this process on a loopback
// port, adding Ugreen-User-* headers. This service then opens SSH/SFTP sessions to the NAS's own
// sshd on 127.0.0.1, so commands run as a real login user (with sudo) outside the app sandbox.
package main

import (
	"context"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func listenPort(flagPort int) string {
	if flagPort != 0 {
		return itoa(flagPort)
	}
	for _, k := range []string{"APP_HTTP_PORT", "UGAPP_PORT_HTTP"} {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return "21010"
}

func itoa(n int) string { return strconv.Itoa(n) }

func main() {
	port := flag.Int("port", 0, "listen port (default: $APP_HTTP_PORT / $UGAPP_PORT_HTTP)")
	flag.Parse()

	dataDir := os.Getenv("UGAPP_DATA_DIR")
	if dataDir == "" {
		dataDir = "."
	}
	standalone := os.Getenv("NASSSH_STANDALONE") == "1"
	srv := NewServer(Config{
		HostKeyFile: dataDir + "/known_hosts.json",
		Standalone:  standalone,
		WWW:         os.Getenv("NASSSH_WWW"),
		TargetHost:  os.Getenv("NASSSH_TARGET"),
		// Developer escape hatch for running outside UGOS (no gateway). Never set in the package.
		DevNoAuth: os.Getenv("NASSSH_DEV_NOAUTH") == "1",
	})

	listenHost := "127.0.0.1"
	if v := os.Getenv("NASSSH_LISTEN_HOST"); v != "" && standalone {
		listenHost = v // e.g. 0.0.0.0 inside a container
	}
	httpSrv := &http.Server{
		Addr:              net.JoinHostPort(listenHost, listenPort(*port)),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}
	go func() {
		log.Printf("nas-ssh-console listening on %s", httpSrv.Addr)
		if err := httpSrv.ListenAndServe(); err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()

	// UGOS sends SIGTERM and kills after 10s: shut down gracefully.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, os.Interrupt)
	<-sig
	srv.CloseAll()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
}
