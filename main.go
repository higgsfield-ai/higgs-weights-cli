package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"slices"
	"syscall"

	"github.com/urfave/cli/v3"
	"github.com/zalando/go-keyring"
	"golang.org/x/term"
)

var version = "dev"

type problem struct {
	Exit      int    `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func (p *problem) Error() string { return p.Message }
func fail(exit int, code, message string) error {
	return &problem{Exit: exit, Code: code, Message: message, Retryable: exit == 7}
}
func invalid(msg string) error   { return fail(2, "INVALID_ARGUMENT", msg) }
func integrity(msg string) error { return fail(8, "INTEGRITY_ERROR", msg) }
func disk(msg string) error      { return fail(9, "LOCAL_ERROR", msg) }
func network() error {
	return fail(7, "TRANSFER_FAILED", "Transfer interrupted. Retry the same command to resume.")
}
func codeOf(err error) string {
	var p *problem
	if errors.As(err, &p) {
		return p.Code
	}
	return ""
}

type options struct {
	consumerGPU                    bool
	command, directory, revision   string
	paths, include, exclude        []string
	workers                        int
	dry, quiet, machine, noBrowser bool
}

func (o options) displayName() string {
	if o.consumerGPU {
		return "Magi-2 Local (INT4)"
	}
	return "MAGI-2"
}

var keyFormat = regexp.MustCompile(`^[a-fA-F0-9]{8}(-[a-fA-F0-9]{4}){3}-[a-fA-F0-9]{12}:[!-~]{1,1000}$`)

func interactive() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stderr.Fd())) && os.Getenv("CI") == ""
}

func readKey(ctx context.Context) ([]byte, error) {
	fd := int(os.Stdin.Fd())
	original, err := term.GetState(fd)
	if err != nil {
		return nil, err
	}
	defer term.Restore(fd, original)
	type input struct {
		value []byte
		err   error
	}
	result := make(chan input, 1)
	go func() {
		value, err := term.ReadPassword(fd)
		result <- input{value, err}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case answer := <-result:
		return answer.value, answer.err
	}
}

const apiKeysURL = "https://open.higgsfield.ai/api-keys"

func openAPIKeys() {
	if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_CLIENT") != "" || os.Getenv("SSH_TTY") != "" {
		return
	}
	var launcher *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		launcher = exec.Command("/usr/bin/open", apiKeysURL)
	case "linux":
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return
		}
		launcher = exec.Command("xdg-open", apiKeysURL)
	default:
		return
	}
	launcher.Env = []string{}
	for _, name := range []string{"HOME", "PATH", "USER", "LANG", "DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "XDG_CURRENT_DESKTOP", "XDG_CONFIG_HOME", "XDG_DATA_DIRS", "DBUS_SESSION_BUS_ADDRESS"} {
		if value, ok := os.LookupEnv(name); ok {
			launcher.Env = append(launcher.Env, name+"="+value)
		}
	}
	if launcher.Start() == nil {
		go launcher.Wait()
	}
}

func credentials(ctx context.Context, o options, env string) (string, error) {
	action := o.command
	service := "ai.higgsfield.weights." + env
	key, present := os.LookupEnv("HIGGSFIELD_API_KEY")
	if action == "login" || action == "logout" {
		if present {
			fmt.Fprintln(os.Stderr, "HIGGSFIELD_API_KEY overrides the system keyring.")
		}
		if action == "logout" {
			if err := keyring.Delete(service, "api"); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				return "", disk("Could not remove the key from the system keyring.")
			}
			fmt.Println("Stored key removed.")
			return "", nil
		}
		if env == "production" {
			fmt.Fprintln(os.Stderr, "Create an API key at", apiKeysURL)
		}
		if !interactive() {
			return "", fail(3, "TTY_REQUIRED", "Use HIGGSFIELD_API_KEY on headless systems.")
		}
		if env == "production" && !o.noBrowser {
			openAPIKeys()
		}
		fmt.Fprint(os.Stderr, "Paste your Higgsfield API key for ", env, " (id:secret, input hidden)> ")
		raw, err := readKey(ctx)
		defer clear(raw)
		fmt.Fprintln(os.Stderr)
		if err != nil || !keyFormat.Match(raw) {
			return "", fail(3, "INVALID_KEY", "Expected a UUID and secret separated by a colon.")
		}
		if err = keyring.Set(service, "api", string(raw)); err != nil {
			return "", disk("System keyring unavailable. Use HIGGSFIELD_API_KEY.")
		}
		fmt.Println("Key saved. Run higgs info magi-2 to check access.")
		return "", nil
	}
	if !present {
		key, _ = keyring.Get(service, "api")
	}
	if !keyFormat.MatchString(key) {
		return "", fail(3, "UNAUTHENTICATED", "Use higgs auth login or set HIGGSFIELD_API_KEY to id:secret.")
	}
	return key, nil
}

func run(ctx context.Context, o options) error {
	env := os.Getenv("HIGGS_ENV")
	if env == "" {
		env = "production"
	}
	if env != "production" && env != "dev" {
		return invalid("HIGGS_ENV must be production or dev.")
	}
	key, err := credentials(ctx, o, env)
	if err != nil || o.command == "login" || o.command == "logout" {
		return err
	}
	client := newClient(env, key)
	return client.execute(ctx, o)
}
func (client *apiClient) execute(ctx context.Context, o options) error {
	switch o.command {
	case "info":
		model, err := client.modelInfo(ctx, o)
		if err != nil {
			return err
		}
		if o.machine {
			return json.NewEncoder(os.Stdout).Encode(map[string]card{"model": model})
		}
		fmt.Printf("%s  %s  %d files  %d bytes\n", o.displayName(), model.Revision, model.Count, model.Bytes)
		return nil
	case "download":
		return client.download(ctx, o)
	default:
		return invalid("Unknown command. See higgs --help.")
	}
}

func execute() int {
	args := os.Args[1:]
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := newCommand(run).Run(ctx, os.Args)
	if ctx.Err() != nil {
		err = fail(130, "INTERRUPTED", "Interrupted. Repeat the command to resume.")
	}
	if err == nil {
		return 0
	}
	var p *problem
	if !errors.As(err, &p) {
		p = &problem{Exit: 9, Code: "LOCAL_ERROR", Message: "Local operation failed."}
	}
	if slices.Contains(args, "--json") {
		_ = json.NewEncoder(os.Stdout).Encode(p)
	} else {
		fmt.Fprintln(os.Stderr, p.Code, p.Message)
	}
	return p.Exit
}
func main() {
	cli.VersionPrinter = func(command *cli.Command) {
		fmt.Fprintln(command.Writer, command.Name, command.Version)
	}
	os.Exit(execute())
}
