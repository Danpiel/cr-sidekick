//go:build !windows

package main

import "context"

// renameProgram: only Windows has a setup; elsewhere the user put the program where it is.
func (a *app) renameProgram(context.Context) {}
