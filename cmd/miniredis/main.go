// Command miniredis runs a MiniRedis server.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/Luppole/MiniRedis/internal/aof"
	"github.com/Luppole/MiniRedis/internal/server"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "miniredis:", err)
		os.Exit(1)
	}
}

func run() error {
	addr := flag.String("addr", "127.0.0.1:6379", "`address` to listen on")
	path := flag.String("aof", "appendonly.aof", "`file` to save the data in, or \"\" to keep it in memory only")
	fsync := flag.String("fsync", string(aof.EverySec), "when to sync the file to the disk: always, everysec or no")
	password := flag.String("password", os.Getenv("MINIREDIS_PASSWORD"), "password that clients need, by default $MINIREDIS_PASSWORD")
	maxClients := flag.Int("maxclients", 10000, "how many clients can connect at once")
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if flag.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flag.Arg(0))
	}
	if *version {
		fmt.Println("MiniRedis", server.Version)
		return nil
	}
	policy, err := aof.ParsePolicy(*fsync)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return server.ListenAndServe(ctx, *addr, server.Config{
		AOFPath:    *path,
		Fsync:      policy,
		Password:   *password,
		MaxClients: *maxClients,
		Logger:     slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
}
