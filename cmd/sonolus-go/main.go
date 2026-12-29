// sonolus-go is the Go implementation of the Sonolus engine compiler.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

func main() {
	if err := runCLI(os.Args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fatalf("%v", err)
	}
}

func runCLI(args []string) error {
	if len(args) == 0 {
		usage(os.Stderr)
		return fmt.Errorf("command is required")
	}
	if len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		usage(os.Stdout)
		return nil
	}
	if args[0] == "-version" || args[0] == "--version" || args[0] == "version" {
		fmt.Println(currentBuildMetadata())
		return nil
	}

	command, args := args[0], args[1:]
	switch command {
	case "mod":
		if len(args) == 0 || args[0] != "init" {
			return fmt.Errorf("mod requires the init subcommand")
		}
		flags := commandFlags("mod init")
		dependencyVersion := flags.String("sonolus-version", defaultSonolusVersion(), "sonolus-go module version")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() == 0 {
			return fmt.Errorf("mod init requires a module name")
		}
		if flags.NArg() > 2 {
			return fmt.Errorf("mod init accepts a module name and at most one project directory")
		}
		directory := "."
		if flags.NArg() == 2 {
			directory = flags.Arg(1)
		}
		return cmdModInit(directory, flags.Arg(0), *dependencyVersion)
	case "work":
		if len(args) == 0 || args[0] != "init" {
			return fmt.Errorf("work requires the init subcommand")
		}
		flags := commandFlags("work init")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		return cmdWorkInit(flags.Args())
	case "init":
		flags := commandFlags(command)
		if err := flags.Parse(args); err != nil {
			return err
		}
		if flags.NArg() > 1 {
			return fmt.Errorf("init accepts at most one target directory")
		}
		directory := "."
		if flags.NArg() == 1 {
			directory = flags.Arg(0)
		}
		return cmdInit(directory)
	case "build":
		flags := commandFlags(command)
		out := flags.String("o", "", "output engine name (requires exactly one engine)")
		mode := flags.String("m", "all", "engine mode: play, watch, preview, tutorial, all")
		optimization := flags.Int("O", 2, "optimization level: 0=minimal, 1=fast, 2=standard")
		rom := flags.String("rom", "", "path to raw float32 ROM file (optional)")
		checks := flags.String("runtime-checks", "none", "runtime checks: none, terminate, notify")
		stats := flags.Bool("stats", false, "print compilation timing")
		if err := flags.Parse(args); err != nil {
			return err
		}
		return cmdBuild(flags.Args(), *out, *mode, *optimization, *rom, *checks, *stats)
	case "vet":
		flags := commandFlags(command)
		mode := flags.String("m", "all", "engine mode: play, watch, preview, tutorial, all")
		optimization := flags.Int("O", 2, "optimization level: 0=minimal, 1=fast, 2=standard")
		rom := flags.String("rom", "", "path to raw float32 ROM file (optional)")
		checks := flags.String("runtime-checks", "none", "runtime checks: none, terminate, notify")
		stats := flags.Bool("stats", false, "print compilation timing")
		if err := flags.Parse(args); err != nil {
			return err
		}
		return cmdVet(flags.Args(), *mode, *optimization, *rom, *checks, *stats)
	case "list":
		flags := commandFlags(command)
		if err := flags.Parse(args); err != nil {
			return err
		}
		return cmdList(flags.Args(), os.Stdout)
	case "dev":
		flags := commandFlags(command)
		out := flags.String("o", "", "development engine name")
		addr := flags.String("addr", ":8080", "development server listen address")
		optimization := flags.Int("O", 2, "optimization level: 0=minimal, 1=fast, 2=standard")
		rom := flags.String("rom", "", "path to raw float32 ROM file (optional)")
		checks := flags.String("runtime-checks", "notify", "runtime checks: none, terminate, notify")
		stats := flags.Bool("stats", false, "print compilation timing")
		if err := flags.Parse(args); err != nil {
			return err
		}
		return cmdDev(flags.Args(), *out, *addr, *optimization, *rom, *checks, *stats)
	default:
		usage(os.Stderr)
		return fmt.Errorf("unknown command %q", command)
	}
}

func commandFlags(command string) *flag.FlagSet {
	flags := flag.NewFlagSet("sonolus-go "+command, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	return flags
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "usage: sonolus-go mod init [-sonolus-version <v2.x.y>] <module-name> [project-directory]")
	fmt.Fprintln(w, "       sonolus-go work init [module-directory...]")
	fmt.Fprintln(w, "       sonolus-go init [engine-directory]")
	fmt.Fprintln(w, "       sonolus-go build [-o <name>] [-m <mode>] [-O 0|1|2] [-rom <file>] [-runtime-checks <level>] [-stats] <package-pattern>...")
	fmt.Fprintln(w, "       sonolus-go vet [-m <mode>] [-O 0|1|2] [-rom <file>] [-runtime-checks <level>] [-stats] <package-pattern>...")
	fmt.Fprintln(w, "       sonolus-go list <package-pattern>...")
	fmt.Fprintln(w, "       sonolus-go dev [-o <name>] [-addr <:8080>] [-O 0|1|2] [-rom <file>] [-runtime-checks <level>] [-stats] <package-pattern>...")
	fmt.Fprintln(w, "       sonolus-go version")
	fmt.Fprintln(w, "  build modes: play, watch, preview, tutorial, all (default)")
	fmt.Fprintln(w, "  opt levels:  0=minimal, 1=fast, 2=standard (default)")
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}
