package main

import (
	"context"
	"testing"
	"time"
)

func TestASecondStartReachesTheRunningSidekick(t *testing.T) {
	if signalInstance(instanceShow) {
		t.Skip("a Sidekick runs in this session")
	}
	ctx, cancel := context.WithCancel(t.Context())
	shown, quit, ended := make(chan struct{}, 4), make(chan struct{}, 1), make(chan struct{})
	go func() {
		listenInstance(ctx, func() { shown <- struct{}{} }, func() { quit <- struct{}{} })
		close(ended)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !signalInstance(instanceShow) {
		if time.Now().After(deadline) {
			t.Fatal("nobody listens")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-shown:
	case <-time.After(5 * time.Second):
		t.Fatal("the window was not asked for")
	}
	cancel()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("still listening after the end")
	}
	if signalInstance(instanceShow) {
		t.Error("the event outlives its listener")
	}
	if len(quit) > 0 {
		t.Error("asked to quit")
	}
}
