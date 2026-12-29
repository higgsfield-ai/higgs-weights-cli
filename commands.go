package main

import (
	"context"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/urfave/cli/v3"
)

const (
	consumerModel    = "magi-2-local"
	consumerRevision = "9f2152676e2d0f7f"
)

func commandGroup(_ context.Context, command *cli.Command) error {
	if command.Args().Present() {
		return invalid("Unknown command. See higgs --help.")
	}
	if command == command.Root() {
		return cli.ShowRootCommandHelp(command)
	}
	return cli.ShowSubcommandHelp(command)
}

func newCommand(handle func(context.Context, options) error) *cli.Command {
	action := func(ctx context.Context, command *cli.Command) error {
		selected, err := commandOptions(command)
		if err != nil {
			return err
		}
		return handle(ctx, selected)
	}
	jsonFlag := func() *cli.BoolFlag {
		return &cli.BoolFlag{Name: "json", Usage: "Print one JSON result without prompting"}
	}
	return &cli.Command{
		Name: "higgs", Version: version, Usage: "MAGI-2 Model Weights", Action: commandGroup,
		Description: "Use higgs auth login or set HIGGSFIELD_API_KEY. Set HIGGS_ENV=dev for the development API.",
		OnUsageError: func(_ context.Context, command *cli.Command, _ error, _ bool) error {
			return invalid("Invalid options. See " + command.FullName() + " --help.")
		},
		Commands: []*cli.Command{
			{Name: "auth", Usage: "Manage the Higgsfield API key", Action: commandGroup, Commands: []*cli.Command{
				{Name: "login", Usage: "Open the API keys page and save a key in the system keyring", Action: action,
					Flags: []cli.Flag{&cli.BoolFlag{Name: "no-browser", Usage: "Show the link without opening a browser"}}},
				{Name: "logout", Usage: "Remove the saved API key", Action: action},
			}},
			{Name: "info", ArgsUsage: "magi-2 | magi-2-local", Usage: "Show the release, file count and size", Action: action, Flags: []cli.Flag{jsonFlag()}},
			{Name: "download", Usage: "Download or resume selected weights", UsageText: "higgs download (magi-2 | magi-2-local) [PATH ...] [OPTIONS]", Action: action,
				Description:               "higgs download magi-2 --local-dir ./magi-2\nhiggs download magi-2 ckpt/base/ --local-dir ./magi-2\nhiggs download magi-2 --include \"*.safetensors\" --exclude \"ckpt/vae/**\"\nhiggs download magi-2-local --local-dir ./magi-2-local",
				DisableSliceFlagSeparator: true,
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "local-dir", Value: "./magi-2", DefaultText: "./<model>", Usage: "Destination root"},
					&cli.StringFlag{Name: "revision", Usage: "Exact revision or main for magi-2 (INT4 uses a fixed revision)"},
					&cli.StringSliceFlag{Name: "include", Usage: "Include a matching glob, repeatable"},
					&cli.StringSliceFlag{Name: "exclude", Usage: "Exclude a matching glob, repeatable"},
					&cli.IntFlag{Name: "max-workers", Value: 8, Config: cli.IntegerConfig{Base: 10}, Usage: "Concurrent HTTP ranges, 1–8 (up to 4 per file)"},
					&cli.BoolFlag{Name: "dry-run", Usage: "Preview without writing files or signing ranges"},
					&cli.BoolFlag{Name: "quiet", Usage: "Print only the final path on success"},
					&cli.BoolFlag{Name: "non-interactive", Hidden: true},
					jsonFlag(),
				}},
		},
	}
}

func safeText(value string) bool {
	return utf8.ValidString(value) && strings.IndexFunc(value, func(character rune) bool {
		return !unicode.IsPrint(character)
	}) == -1
}

func commandOptions(command *cli.Command) (options, error) {
	o := options{command: command.Name}
	args := command.Args()
	if command.Name == "login" || command.Name == "logout" {
		o.noBrowser = command.Name == "login" && command.Bool("no-browser")
		if args.Present() {
			return o, invalid("API keys cannot be passed as arguments.")
		}
		return o, nil
	}
	o.consumerGPU = args.First() == consumerModel || args.First() == "magi-2-for-consumer-gpu"
	if (!o.consumerGPU && args.First() != "magi-2") || (command.Name != "download" && args.Len() != 1) {
		return o, invalid("Expected magi-2 or magi-2-local. See higgs --help.")
	}
	if o.consumerGPU {
		o.revision = consumerRevision
	}
	if command.Name == "info" || command.Name == "download" {
		o.machine = command.Bool("json")
	}
	if command.Name != "download" {
		return o, nil
	}
	o.paths = args.Tail()
	o.include = command.StringSlice("include")
	o.exclude = command.StringSlice("exclude")
	o.directory = command.String("local-dir")
	if o.consumerGPU {
		if command.IsSet("revision") && command.String("revision") != consumerRevision {
			return o, invalid("magi-2-local uses a fixed revision. Omit --revision.")
		}
		if !command.IsSet("local-dir") {
			o.directory = "./" + args.First()
		}
	} else {
		o.revision = command.String("revision")
	}
	o.workers = command.Int("max-workers")
	o.dry = command.Bool("dry-run")
	o.quiet = command.Bool("quiet")
	if o.directory == "" || strings.HasPrefix(o.directory, "--") || !safeText(o.directory) {
		return o, invalid("Invalid local directory.")
	}
	if command.IsSet("revision") && o.revision != "main" && !exactRevision(o.revision) {
		return o, invalid("Invalid revision.")
	}
	if o.workers < 1 || o.workers > 8 {
		return o, invalid("--max-workers must be between 1 and 8.")
	}
	for _, name := range o.paths {
		if !validPath(strings.TrimSuffix(name, "/")) {
			return o, invalid("Invalid model path.")
		}
	}
	if len(o.paths) > 0 && len(o.include)+len(o.exclude) > 0 {
		return o, invalid("Use paths or filters separately.")
	}
	for _, patterns := range [][]string{o.include, o.exclude} {
		for _, pattern := range patterns {
			if _, err := path.Match(pattern, ""); err != nil || pattern == "" || !safeText(pattern) || strings.HasPrefix(pattern, "--") || strings.Contains(pattern, `\`) {
				return o, invalid("Invalid glob.")
			}
		}
	}
	if o.quiet && (o.machine || o.dry) {
		return o, invalid("--quiet conflicts with --json and --dry-run.")
	}
	return o, nil
}
