// Command almanac scaffolds an almanac, and adds workflows, prompts and event sources to one
// (R-46). What it makes builds against the clone of Almanac this command was built from.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ivy/almanac/diag"
	"github.com/ivy/almanac/version"
)

const usage = "usage: almanac new NAME [--library DIR] | almanac generate workflow|prompt|source NAME | almanac explain CODE"

func main() {
	if err := command(os.Args[1:], os.Stdout).Execute(); err != nil {
		var d *diag.Error
		if errors.As(err, &d) {
			fmt.Fprint(os.Stderr, diag.Render(d, diag.Human))
		} else {
			fmt.Fprintf(os.Stderr, "almanac: %v\n", err)
		}
		os.Exit(1)
	}
}

func command(args []string, out io.Writer) *cobra.Command {
	notACommand := func(cause error) error {
		e := diag.NotACommand(strings.Join(args, " "), usage)
		e.Cause = cause
		return e
	}
	one := func(_ *cobra.Command, args []string) error {
		if len(args) != 1 {
			return notACommand(nil)
		}
		return nil
	}
	group := func(use, short string) *cobra.Command {
		return &cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.ArbitraryArgs,
			RunE:  func(*cobra.Command, []string) error { return notACommand(nil) },
		}
	}

	root := group("almanac", "Scaffold an almanac, and add to one")
	root.Version = version.String()
	root.SilenceUsage = true
	root.SilenceErrors = true
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetArgs(args)
	root.SetOut(out)
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return notACommand(err) })
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		_, _ = fmt.Fprintf(out, "%s\n\n%s\n", usage, cmd.Short)
		if cmd.HasAvailableLocalFlags() {
			_, _ = fmt.Fprintf(out, "\nFlags:\n%s", cmd.LocalFlags().FlagUsages())
		}
	})

	s := scaffold{out: out}
	var library string
	create := &cobra.Command{
		Use:   "new NAME",
		Short: "Create an almanac in a new directory",
		Args:  one,
		RunE:  func(_ *cobra.Command, args []string) error { return s.create(args[0], library) },
	}
	create.Flags().StringVar(&library, "library", clone(), "the clone of Almanac the new almanac builds against")

	generate := group("generate", "Add to the almanac in the current directory")
	generate.AddCommand(
		&cobra.Command{
			Use:   "workflow NAME",
			Short: "Add a workflow, with an event of its own, and register it",
			Args:  one,
			RunE:  func(_ *cobra.Command, args []string) error { return s.workflow(args[0]) },
		},
		&cobra.Command{
			Use:   "prompt NAME",
			Short: "Add an agent's prompt",
			Args:  one,
			RunE:  func(_ *cobra.Command, args []string) error { return s.prompt(args[0]) },
		},
		&cobra.Command{
			Use:   "source NAME",
			Short: "Add an event from a new source, for any workflow to use",
			Args:  one,
			RunE:  func(_ *cobra.Command, args []string) error { return s.source(args[0]) },
		},
	)

	explain := &cobra.Command{
		Use:   "explain CODE",
		Short: "Print the long form of an error",
		Args:  one,
		RunE: func(_ *cobra.Command, args []string) error {
			page, err := diag.Explain(args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(out, strings.TrimSuffix(page, "\n"))
			return err
		},
	}
	root.AddCommand(create, generate, explain)
	return root
}
