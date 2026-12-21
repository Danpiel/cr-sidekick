//go:build !windows

package main

import "context"

const (
	instanceShow = "show"
	instanceQuit = "quit"
)

// signalInstance has no way to the running Sidekick outside Windows.
func signalInstance(string) bool { return false }

func listenInstance(ctx context.Context, _, _ func()) { <-ctx.Done() }
