//go:build !unix

package main

import (
	"context"

	"k8s.io/client-go/tools/remotecommand"
)

// newSizeQueue: no window-change signal here; the remote terminal keeps its default size.
func newSizeQueue(context.Context, int) remotecommand.TerminalSizeQueue { return nil }
