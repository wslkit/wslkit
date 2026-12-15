//go:build !windows

package cli

import "fmt"

func (a *App) log(args []string) int {
	fmt.Fprintln(a.Stderr, "wslkit log runs on Windows")
	return ExitUsage
}
