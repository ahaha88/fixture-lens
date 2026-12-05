package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/fixture-lens/fixture-lens/internal/engine"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	subcmd := os.Args[1]
	args := os.Args[2:]

	switch subcmd {
	case "list-fixtures":
		if err := runListFixtures(args); err != nil {
			fmt.Fprintf(os.Stderr, "fixture-lens list-fixtures: %v\n", err)
			os.Exit(1)
		}
	case "inspect":
		if err := runInspect(args); err != nil {
			fmt.Fprintf(os.Stderr, "fixture-lens inspect: %v\n", err)
			os.Exit(1)
		}
	case "-h", "--help", "help":
		printUsage()
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n", subcmd)
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, "Usage:")
	fmt.Fprintln(os.Stderr, "  fixture-lens list-fixtures --file <path> [--format markdown|json]")
	fmt.Fprintln(os.Stderr, "  fixture-lens inspect --file <path> --line <n> --col <n> [--format markdown|json]")
}

func runListFixtures(args []string) error {
	fs := flag.NewFlagSet("list-fixtures", flag.ContinueOnError)
	filePath := fs.String("file", "", "path to Go test file")
	format := fs.String("format", "markdown", "output format: markdown or json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *filePath == "" {
		return fmt.Errorf("--file is required")
	}

	wd, _ := os.Getwd()
	eng := engine.New(wd)
	res, err := eng.ListFixtures(*filePath, nil)
	if err != nil {
		return err
	}

	switch *format {
	case "markdown", "md":
		fmt.Print(engine.FormatListMarkdown(res))
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	default:
		return fmt.Errorf("unsupported format %q (expected markdown or json)", *format)
	}
	return nil
}

func runInspect(args []string) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	filePath := fs.String("file", "", "path to Go test file")
	line := fs.Int("line", 0, "1-based line number")
	col := fs.Int("col", 0, "1-based column number")
	format := fs.String("format", "markdown", "output format: markdown or json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *filePath == "" {
		return fmt.Errorf("--file is required")
	}
	if *line <= 0 || *col <= 0 {
		return fmt.Errorf("--line and --col must be >= 1")
	}

	wd, _ := os.Getwd()
	eng := engine.New(wd)
	res, err := eng.Inspect(*filePath, *line-1, *col-1, nil)
	if err != nil {
		return err
	}

	switch *format {
	case "markdown", "md":
		if res != nil && res.Markdown != "" {
			fmt.Println(res.Markdown)
		}
	case "json":
		if res == nil {
			res = &engine.InspectResult{Kind: "none"}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	default:
		return fmt.Errorf("unsupported format %q (expected markdown or json)", *format)
	}
	return nil
}
