package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"ccnu-kb-cli/cmd"
	"ccnu-kb-cli/internal/output"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := &cmd.App{
		In:     os.Stdin,
		Out:    os.Stdout,
		ErrOut: os.Stderr,
	}

	root := cmd.NewRootCmd(app)
	if err := root.ExecuteContext(ctx); err != nil {
		exitErr := cmd.ResolveExitError(err)
		if !exitErr.Silent {
			if app.Opts.Format == "text" {
				fmt.Fprintf(os.Stderr, "错误 [%s]: %s\n", exitErr.Payload.Code, exitErr.Payload.Message)
				if exitErr.Payload.Hint != "" {
					fmt.Fprintf(os.Stderr, "提示: %s\n", exitErr.Payload.Hint)
				}
			} else {
				_ = output.WriteJSON(os.Stderr, output.ErrorEnvelope{
					OK:    false,
					Error: exitErr.Payload,
				}, app.Opts.Pretty)
			}
		}
		os.Exit(exitErr.Code)
	}
}
