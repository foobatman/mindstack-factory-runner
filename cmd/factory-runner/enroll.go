package main

import (
	"context"
	"errors"
	"flag"
	"fmt"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/uplink"
)

// defaultControlPlane is a control plane running on this Mac.
const defaultControlPlane = "http://127.0.0.1:8080"

// enroll connects this Mac to a control plane with a one-time code. The control
// plane can then send tasks, but only for the repositories approved here.
func enroll(ctx context.Context, dir config.Dir, args []string) error {
	flags := flag.NewFlagSet("enroll", flag.ContinueOnError)
	address := flags.String("url", defaultControlPlane, "control plane address")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("usage: factory runner enroll [-url URL] <code>")
	}
	old, err := uplink.Load(dir)
	if err != nil {
		return err
	}
	if old != nil {
		return fmt.Errorf("already enrolled with %s: run factory runner unenroll first", old.URL)
	}
	id, err := uplink.Enroll(ctx, dir, *address, flags.Arg(0), version)
	if err != nil {
		return err
	}
	fmt.Printf("enrolled as %s for %s\n", plain(id.RunnerID), plain(id.Owner))
	cfg, err := dir.Load()
	if err != nil {
		return err
	}
	if len(cfg.Repos) == 0 {
		fmt.Println("approve the repositories it may send work for: factory runner repo add <owner/name>")
	} else {
		fmt.Println("it may send work for:", cfg.Repos)
	}
	if !runnerRunning(dir) {
		fmt.Println("start the runner with: factory runner start")
	}
	return nil
}
