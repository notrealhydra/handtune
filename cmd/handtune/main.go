// Command handtune serves the HandTune gesture-controlled music UI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/sshcomet/handtune/internal/library"
	"github.com/sshcomet/handtune/internal/player"
	"github.com/sshcomet/handtune/internal/server"
	"github.com/sshcomet/handtune/web"
)

// version is overridden at build time: -ldflags "-X main.version=1.2.3".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "handtune:", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		addr     = flag.String("addr", envOr("HANDTUNE_ADDR", "127.0.0.1:8080"), "address to listen on (use 0.0.0.0:8080 to allow other devices)")
		music    = flag.String("music", envOr("HANDTUNE_MUSIC", ""), "folder of music files (mp3, flac, ogg, opus, m4a, aac, wav); empty = Spotify/YouTube Music playlist")
		playlist = flag.String("playlist", envOr("HANDTUNE_PLAYLIST", library.DefaultSpotifyPlaylist), "Spotify playlist URL or ID resolved via YouTube Music (empty = demo library)")
		demo     = flag.Bool("demo", false, "force the built-in demo library even if -music or -playlist is set")
		webDir  = flag.String("web", "", "serve the UI from this folder instead of the embedded copy (for UI development)")
		origins = flag.String("allow-origin", "", "comma-separated extra browser origins allowed to call the API (e.g. http://192.168.1.20:3000)")
		showVer = flag.Bool("version", false, "print version and exit")
	)
	flag.Parse()
	if *showVer {
		fmt.Println("handtune", version)
		return nil
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lib, source := buildLibrary(ctx, log, *music, *playlist, *demo)

	webFS := web.FS()
	if *webDir != "" {
		webFS = os.DirFS(*webDir)
		log.Info("serving UI from disk", "dir", *webDir)
	}

	pl := player.New(lib)
	var extra []string
	for _, o := range strings.Split(*origins, ",") {
		if o = strings.TrimSpace(o); o != "" {
			extra = append(extra, o)
		}
	}
	srv := server.New(server.Config{
		Addr: *addr, Source: source, Version: version, AllowedOrigins: extra, Web: webFS, Logger: log,
	}, lib, pl)

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	log.Info("HandTune is running", "url", "http://"+displayAddr(ln.Addr().String()), "source", source, "tracks", lib.Len(), "version", version)
	if !isLoopback(ln.Addr()) {
		log.Warn("listening on a non-loopback address: anyone on your network can control playback")
	}

	errc := make(chan error, 1)
	go func() { errc <- httpSrv.Serve(ln) }()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
		return httpSrv.Shutdown(sctx)
	}
	return nil
}

// buildLibrary returns the library to serve. It tries local files (-music),
// then the Spotify + YouTube Music playlist (-playlist), and falls back to
// the generated demo catalogue so the UI always has content.
func buildLibrary(ctx context.Context, log *slog.Logger, dir, playlist string, forceDemo bool) (*library.Library, string) {
	if dir != "" && !forceDemo {
		lib := library.New(&library.Local{Root: dir})
		if err := lib.Rescan(ctx); err != nil {
			log.Warn("scanning music folder", "dir", dir, "err", err)
		}
		if lib.Len() > 0 {
			return lib, "local"
		}
		log.Warn("no playable files found, falling back", "dir", dir)
	}
	if playlist != "" && !forceDemo {
		log.Info("loading Spotify playlist via YouTube Music InnerTube", "playlist", library.ExtractSpotifyPlaylistID(playlist))
		lib := library.New(&library.YTMusic{PlaylistURL: playlist})
		if err := lib.Rescan(ctx); err != nil {
			log.Warn("loading YouTube Music playlist", "err", err)
		}
		if lib.Len() > 0 {
			return lib, "ytmusic"
		}
		log.Warn("no YouTube Music songs resolved, using the demo library")
	}
	lib := library.New(&library.Demo{})
	_ = lib.Rescan(ctx)
	return lib, "demo"
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func displayAddr(a string) string {
	if strings.HasPrefix(a, "[::]:") || strings.HasPrefix(a, "0.0.0.0:") {
		return "localhost:" + a[strings.LastIndex(a, ":")+1:]
	}
	return a
}

func isLoopback(a net.Addr) bool {
	if t, ok := a.(*net.TCPAddr); ok {
		return t.IP.IsLoopback()
	}
	return false
}
