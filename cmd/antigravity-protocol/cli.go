package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/killerprojecte/antigravity-protocol/internal/auth"
	"github.com/killerprojecte/antigravity-protocol/internal/clientconfig"
	"github.com/killerprojecte/antigravity-protocol/internal/config"
	"github.com/killerprojecte/antigravity-protocol/internal/gateway"
	"github.com/killerprojecte/antigravity-protocol/internal/protocol"
	"github.com/killerprojecte/antigravity-protocol/internal/state"
	"github.com/killerprojecte/antigravity-protocol/internal/wire"
)

const usage = `antigravity-protocol — OpenAI Responses gateway for Antigravity CLI ` + gateway.NativeVersion + `

Usage:
  antigravity-protocol serve [--config FILE] [--state-dir DIR] [--listen HOST:PORT] [--prompt-bridge=false]
  antigravity-protocol healthcheck [--timeout 3s]
  antigravity-protocol login [--no-browser] [--unified] [--default]
  antigravity-protocol accounts list [--json]
  antigravity-protocol accounts default ACCOUNT_ID
  antigravity-protocol accounts remove ACCOUNT_ID
  antigravity-protocol accounts import --file FILE [--default]
  antigravity-protocol models [--json]
  antigravity-protocol client-config --client pi|opencode|opencode-v1 --model ID
  antigravity-protocol config example
  antigravity-protocol config init [--output FILE]
  antigravity-protocol version

Common options: --config FILE, --state-dir DIR, --account ACCOUNT_ID.
AGP_CONFIG supplies the default config file; an explicit --config overrides it.
Configuration precedence: defaults < JSON config < environment < command flags.
Use COMMAND --help for command-specific options. Keep flags before positional IDs.
Google login is local to this gateway. Configure clients with /v1 as their base URL.
`

func run(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" || args[0] == "help" {
		_, err := io.WriteString(out, usage)
		return err
	}
	if args[0] == "--version" {
		args = []string{"version"}
	}
	// Accept common flags before the command as well as after it.
	var globals []string
	for len(args) > 0 && strings.HasPrefix(args[0], "--") {
		name, value, inline := strings.Cut(args[0], "=")
		if name != "--config" && name != "--state-dir" && name != "--account" {
			return fmt.Errorf("unknown global option %s", name)
		}
		if inline {
			globals = append(globals, name+"="+value)
			args = args[1:]
		} else {
			if len(args) < 2 {
				return fmt.Errorf("%s requires a value", name)
			}
			globals = append(globals, args[:2]...)
			args = args[2:]
		}
	}
	if len(args) == 0 {
		return errors.New("a command is required; use --help")
	}
	command := args[0]
	rest := append([]string(nil), args[1:]...)
	if (command == "accounts" || command == "auth") && len(rest) > 0 {
		rest = append([]string{rest[0]}, append(globals, rest[1:]...)...)
	} else {
		rest = append(globals, rest...)
	}
	switch command {
	case "serve":
		return serveCommand(ctx, rest, out, errOut)
	case "healthcheck":
		return healthcheckCommand(ctx, rest, out, errOut)
	case "login":
		return loginCommand(ctx, rest, in, out, errOut)
	case "auth":
		if len(rest) > 0 && rest[0] == "login" {
			return loginCommand(ctx, rest[1:], in, out, errOut)
		}
		return errors.New("use auth login or accounts list/default/remove/import")
	case "accounts":
		return accountsCommand(ctx, rest, in, out, errOut)
	case "models":
		return modelsCommand(ctx, rest, out, errOut)
	case "client-config":
		return clientConfigCommand(ctx, rest, out, errOut)
	case "config":
		return configCommand(rest, out, errOut)
	case "version":
		if len(rest) > 0 {
			return errors.New("version takes no arguments")
		}
		fmt.Fprintf(out, "antigravity-protocol %s\ncommit: %s\n", version, commit)
		if buildDate != "" {
			fmt.Fprintln(out, "built:", buildDate)
		}
		fmt.Fprintln(out, gateway.ProtocolSummary())
		return nil
	default:
		return fmt.Errorf("unknown command %q; use --help", command)
	}
}

type commonFlags struct{ configPath, stateDir, account string }

func newFlags(name string, out io.Writer) (*flag.FlagSet, *commonFlags) {
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(out)
	common := new(commonFlags)
	f.StringVar(&common.configPath, "config", os.Getenv("AGP_CONFIG"), "JSON configuration file (default AGP_CONFIG)")
	f.StringVar(&common.stateDir, "state-dir", "", "account and response state directory")
	f.StringVar(&common.account, "account", "", "account ID (otherwise the configured/default account)")
	return f, common
}
func (f *commonFlags) load() (config.Config, error) {
	c, err := config.Load(f.configPath)
	if err != nil {
		return c, err
	}
	if f.stateDir != "" {
		c.StateDir = expandHome(f.stateDir)
	}
	if f.account != "" {
		c.Account = f.account
	}
	return c, nil
}
func noArgs(f *flag.FlagSet) error {
	if f.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", f.Arg(0))
	}
	return nil
}
func setFlag(f *flag.FlagSet, name string) bool {
	set := false
	f.Visit(func(value *flag.Flag) {
		if value.Name == name {
			set = true
		}
	})
	return set
}
func writeJSON(out io.Writer, v any) error {
	e := json.NewEncoder(out)
	e.SetIndent("", "  ")
	e.SetEscapeHTML(false)
	return e.Encode(v)
}
func expandHome(path string) string {
	if strings.HasPrefix(path, "~/") {
		if dir, err := os.UserHomeDir(); err == nil {
			return filepath.Join(dir, path[2:])
		}
	}
	return path
}

func openAccounts(c config.Config) (*auth.Manager, error) {
	opts := auth.Options{ConsumerClientID: c.OAuth.ClientID, ConsumerClientSecret: c.OAuth.ClientSecret, UnifiedClientID: c.OAuth.UnifiedClientID, UnifiedClientSecret: c.OAuth.UnifiedClientSecret}
	if c.ProxyURL != "" {
		transport, err := wire.NewTransport(c.ProxyURL)
		if err != nil {
			return nil, errors.New("invalid proxy configuration")
		}
		// The auth source applies the native base/scoped refresh deadlines;
		// a client-wide timeout would also truncate longer named-scope calls.
		opts.HTTPClient = &http.Client{Transport: transport}
	}
	return auth.OpenManager(c.StateDir, opts)
}

func serveCommand(ctx context.Context, args []string, out, errOut io.Writer) error {
	f, common := newFlags("serve", errOut)
	listen := f.String("listen", "", "HTTP listen address (default 127.0.0.1:8787)")
	apiKey := f.String("api-key", "", "gateway API key; prefer AGP_API_KEY to keep it out of shell history")
	route := f.String("route", "", "native route: ccpa or aicode")
	promptBridge := f.Bool("prompt-bridge", true, "use the native base system prompt; false selects legacy passthrough")
	if err := f.Parse(args); err != nil {
		return err
	}
	if err := noArgs(f); err != nil {
		return err
	}
	c, err := common.load()
	if err != nil {
		return err
	}
	if setFlag(f, "listen") {
		c.Listen = *listen
	}
	if setFlag(f, "api-key") {
		c.APIKey = *apiKey
	}
	if setFlag(f, "route") {
		c.Route = *route
	}
	if setFlag(f, "prompt-bridge") {
		c.PromptBridge.Enabled = *promptBridge
	}
	if err = c.Validate(); err != nil {
		return err
	}
	accounts, err := openAccounts(c)
	if err != nil {
		return err
	}
	store, err := state.Open(c.StateDir, state.Options{TTL: time.Duration(c.ResponseTTLHours) * time.Hour, MaxRecords: c.MaxResponseRecords})
	if err != nil {
		return err
	}
	defer store.Close()
	logger := slog.New(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: slog.LevelInfo}))
	app, err := gateway.New(c, accounts, store, gateway.Options{Logger: logger, BackgroundWorkers: true})
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", c.Listen)
	if err != nil {
		_ = app.Shutdown(context.Background())
		return fmt.Errorf("listen: %w", err)
	}
	server := &http.Server{Handler: app, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 1 << 20}
	result := make(chan error, 1)
	go func() { result <- server.Serve(listener) }()
	fmt.Fprintf(errOut, "Listening on http://%s (Responses API: /v1/responses; account dashboard: /)\n", listener.Addr())
	select {
	case <-ctx.Done():
	case err = <-result:
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	appErr := app.Shutdown(shutdownCtx)
	httpErr := server.Shutdown(shutdownCtx)
	if httpErr != nil {
		_ = server.Close()
	}
	return errors.Join(err, appErr, httpErr)
}

func loginCommand(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	f, common := newFlags("login", errOut)
	noBrowser := f.Bool("no-browser", false, "print the authorization URL and paste its final callback URL or code")
	unified := f.Bool("unified", false, "use unified flexible-api login and business/consumer scoped authorization")
	listen := f.String("listen-address", "127.0.0.1:0", "consumer OAuth loopback callback address")
	makeDefault := f.Bool("default", false, "make the newly logged-in account the default")
	if err := f.Parse(args); err != nil {
		return err
	}
	if err := noArgs(f); err != nil {
		return err
	}
	c, err := common.load()
	if err != nil {
		return err
	}
	if err = c.Validate(); err != nil {
		return err
	}
	m, err := openAccounts(c)
	if err != nil {
		return err
	}
	session, err := m.BeginLogin(ctx, auth.LoginOptions{Unified: *unified, NoBrowser: *noBrowser, ListenAddress: *listen, MakeDefault: *makeDefault})
	if err != nil {
		return err
	}
	defer session.Close()
	fmt.Fprintln(out, "Open this authorization URL in your browser:")
	fmt.Fprintln(out, session.AuthURL)
	if !*noBrowser {
		if err = openBrowser(ctx, session.AuthURL); err != nil {
			fmt.Fprintln(errOut, "The browser could not be opened automatically. Open the URL above to continue.")
		}
	}
	var code string
	if session.Manual {
		fmt.Fprint(out, "Paste the final callback URL (recommended) or authorization code: ")
		code, err = readLine(ctx, in)
	} else {
		fmt.Fprintln(out, "Waiting for the Google authorization callback...")
		code, err = session.Wait(ctx)
	}
	if err != nil {
		return err
	}
	a, err := m.CompleteLogin(ctx, session, code)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Logged in: %s\nAccount: %s\nTrack: %s\n", displayEmail(a.Email), a.ID, a.Track)
	if a.Default {
		fmt.Fprintln(out, "This is the default account.")
	}
	return nil
}

func readLine(ctx context.Context, in io.Reader) (string, error) {
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		scanner := bufio.NewScanner(in)
		scanner.Buffer(make([]byte, 1024), 1<<20)
		if scanner.Scan() {
			ch <- result{line: scanner.Text()}
		} else if err := scanner.Err(); err != nil {
			ch <- result{err: err}
		} else {
			ch <- result{err: errors.New("no authorization code supplied")}
		}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case value := <-ch:
		return value.line, value.err
	}
}

func openBrowser(ctx context.Context, target string) error {
	var command string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		command = "open"
		args = []string{target}
	case "windows":
		command = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", target}
	default:
		command = "xdg-open"
		args = []string{target}
	}
	cmd := exec.CommandContext(ctx, command, args...)
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func displayEmail(email string) string {
	if email == "" {
		return "Google account (email unavailable)"
	}
	return email
}

func accountsCommand(ctx context.Context, args []string, in io.Reader, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: accounts list [--json] | default ID | remove ID | import --file FILE [--default]\nCommon flags --config and --state-dir must precede positional IDs.")
		return nil
	}
	sub := args[0]
	f, common := newFlags("accounts "+sub, errOut)
	asJSON := f.Bool("json", false, "print the public account view as JSON")
	file := f.String("file", "", "explicit native token JSON file, or - for stdin")
	makeDefault := f.Bool("default", false, "make imported account the default")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if sub != "list" && sub != "default" && sub != "remove" && sub != "import" {
		return fmt.Errorf("unknown accounts command %q", sub)
	}
	if sub == "default" || sub == "remove" {
		if f.NArg() != 1 {
			return fmt.Errorf("accounts %s requires one account ID", sub)
		}
	} else if err := noArgs(f); err != nil {
		return err
	}
	c, err := common.load()
	if err != nil {
		return err
	}
	m, err := openAccounts(c)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		accounts, err := m.List()
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(out, accounts)
		}
		if len(accounts) == 0 {
			fmt.Fprintln(out, "No accounts. Run antigravity-protocol login.")
			return nil
		}
		table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		fmt.Fprintln(table, "ID\tEMAIL\tTRACK\tUNIFIED\tDEFAULT\tEXPIRES")
		for _, a := range accounts {
			expires := "unknown"
			if !a.ExpiresAt.IsZero() {
				expires = a.ExpiresAt.Format(time.RFC3339)
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%t\t%t\t%s\n", a.ID, displayEmail(a.Email), a.Track, a.Unified, a.Default, expires)
		}
		return table.Flush()
	case "default":
		if err = m.SetDefault(f.Arg(0)); err != nil {
			return err
		}
		fmt.Fprintln(out, "Default account:", f.Arg(0))
		return nil
	case "remove":
		if err = m.Remove(f.Arg(0)); err != nil {
			return err
		}
		fmt.Fprintln(out, "Removed local account:", f.Arg(0))
		return nil
	case "import":
		if *file == "" {
			return errors.New("accounts import requires --file FILE (or --file - for stdin)")
		}
		reader := in
		if *file != "-" {
			opened, e := os.Open(expandHome(*file))
			if e != nil {
				return e
			}
			defer opened.Close()
			reader = opened
		}
		a, e := m.Import(ctx, reader, *makeDefault)
		if e != nil {
			return e
		}
		if *asJSON {
			return writeJSON(out, a)
		}
		fmt.Fprintf(out, "Imported: %s (%s)\n", a.ID, displayEmail(a.Email))
		return nil
	}
	return nil
}

func fetchModels(ctx context.Context, c config.Config) ([]protocol.Model, error) {
	return fetchModelsWithDebug(ctx, c, nil)
}

func fetchModelsWithDebug(ctx context.Context, c config.Config, debugf func(string, ...any)) ([]protocol.Model, error) {
	m, err := openAccounts(c)
	if err != nil {
		return nil, err
	}
	credentials, err := m.Credentials(c.Account)
	if err != nil {
		return nil, err
	}
	opts := gateway.WireOptions(c)
	opts.Debugf = debugf
	opts.Context = ctx
	client := wire.NewClient(credentials, opts)
	defer client.Close()
	return client.Models(ctx)
}

func modelsCommand(ctx context.Context, args []string, out, errOut io.Writer) error {
	f, common := newFlags("models", errOut)
	asJSON := f.Bool("json", false, "print model metadata as JSON")
	debug := f.Bool("debug", false, "print sanitized upstream model-discovery diagnostics to stderr")
	if err := f.Parse(args); err != nil {
		return err
	}
	if err := noArgs(f); err != nil {
		return err
	}
	c, err := common.load()
	if err != nil {
		return err
	}
	if err = c.Validate(); err != nil {
		return err
	}
	var debugf func(string, ...any)
	if *debug {
		debugf = func(format string, args ...any) {
			fmt.Fprintf(errOut, "[models-debug] "+format+"\n", args...)
		}
	}
	models, err := fetchModelsWithDebug(ctx, c, debugf)
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, models)
	}
	table := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(table, "MODEL\tNAME\tTHINKING\tINPUT\tOUTPUT")
	for _, m := range models {
		fmt.Fprintf(table, "%s\t%s\t%t\t%d\t%d\n", m.ID, m.Name, m.SupportsThinking, m.MaxInputTokens, m.MaxOutputTokens)
	}
	return table.Flush()
}

func configCommand(args []string, out, errOut io.Writer) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(out, "Usage: config example | config init [--output FILE] [--force]")
		return nil
	}
	f := flag.NewFlagSet("config "+args[0], flag.ContinueOnError)
	f.SetOutput(errOut)
	output := f.String("output", "antigravity-protocol.json", "destination JSON file")
	force := f.Bool("force", false, "replace an existing output file")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if err := noArgs(f); err != nil {
		return err
	}
	// Deliberately use Defaults, not Load: printing an example must never dump
	// secrets from a real configuration file or the process environment.
	data, err := json.MarshalIndent(config.Defaults(), "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	switch args[0] {
	case "example":
		_, err = out.Write(data)
		return err
	case "init":
		if err = writeOutput(*output, data, *force); err != nil {
			return err
		}
		fmt.Fprintln(out, "Created configuration:", *output)
		return nil
	default:
		return fmt.Errorf("unknown config command %q", args[0])
	}
}

func clientConfigCommand(ctx context.Context, args []string, out, errOut io.Writer) error {
	f, common := newFlags("client-config", errOut)
	client := f.String("client", "", "pi, opencode (current), or opencode-v1 (legacy)")
	modelID := f.String("model", "", "model ID from the account catalog")
	base := f.String("base-url", "", "gateway base URL; defaults to the configured local listener plus /v1")
	keyEnv := f.String("api-key-env", "AGP_API_KEY", "client environment variable containing the gateway key")
	output := f.String("output", "", "write configuration to a new file instead of stdout")
	force := f.Bool("force", false, "replace an existing output file")
	offline := f.Bool("offline", false, "skip model discovery; set explicit client limits/capabilities if needed")
	contextWindow := f.Int("context-window", 0, "override the client's context limit")
	maxTokens := f.Int("max-tokens", 0, "override the client's output limit")
	thinking := f.Bool("thinking", false, "override whether the model returns reasoning; controls require catalog variants")
	images := f.Bool("images", false, "override whether the client accepts images")
	if err := f.Parse(args); err != nil {
		return err
	}
	if err := noArgs(f); err != nil {
		return err
	}
	if *client == "" || *modelID == "" {
		return errors.New("client-config requires --client and --model")
	}
	c, err := common.load()
	if err != nil {
		return err
	}
	if err = c.Validate(); err != nil {
		return err
	}
	model := protocol.Model{ID: *modelID, Raw: protocol.Object{}}
	if !*offline {
		models, e := fetchModels(ctx, c)
		if e != nil {
			return fmt.Errorf("model discovery failed; log in first, or use --offline with explicit model limits: %w", e)
		}
		found := false
		for _, candidate := range models {
			matches := candidate.ID == *modelID
			for _, alias := range candidate.Aliases {
				matches = matches || alias == *modelID
			}
			if matches {
				model = candidate
				if candidate.ID != *modelID {
					// Native variant aliases must keep their fixed model/effort.
					// Resolving a family itself here would lose its other controls.
					model, e = wire.ResolveThinkingVariant(candidate, *modelID, "")
					if e != nil {
						return e
					}
					// A native ID can collide with another user-facing slug
					// (e.g. native flash-low is the medium selector). Preserve
					// the caller's address while keeping resolved capabilities.
					model.ID = *modelID
				}
				found = true
				break
			}
		}
		if !found {
			return errors.New("model is not in this account's catalog; use models to select an available model")
		}
	}
	if *contextWindow < 0 || *maxTokens < 0 {
		return errors.New("model token limits must be nonnegative")
	}
	if *contextWindow > 0 {
		model.MaxInputTokens = *contextWindow
	}
	if *maxTokens > 0 {
		model.MaxOutputTokens = *maxTokens
	}
	if setFlag(f, "thinking") {
		model.SupportsThinking = *thinking
	}
	if model.Raw == nil {
		model.Raw = protocol.Object{}
	}
	if setFlag(f, "images") {
		model.Raw["supportsImages"] = *images
	}
	if model.MaxInputTokens <= 0 || model.MaxOutputTokens <= 0 {
		fmt.Fprintln(errOut, "Model limits were not supplied by the catalog; client defaults are 128000 input and 16384 output tokens. Override with --context-window and --max-tokens if needed.")
	}
	if *base == "" {
		host, port, e := net.SplitHostPort(c.Listen)
		if e != nil {
			return e
		}
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		*base = "http://" + net.JoinHostPort(host, port) + "/v1"
	}
	data, err := clientconfig.Generate(clientconfig.Options{Client: *client, BaseURL: *base, APIKeyEnv: *keyEnv, Model: model})
	if err != nil {
		return err
	}
	if *output != "" {
		if err = writeOutput(*output, data, *force); err != nil {
			return err
		}
		fmt.Fprintln(out, "Created client configuration:", *output)
		return nil
	}
	_, err = out.Write(data)
	return err
}

func writeOutput(path string, data []byte, force bool) error {
	path = expandHome(path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0600)
	if errors.Is(err, os.ErrExist) {
		return errors.New("output file already exists; merge the generated provider into it, or use --force to replace it")
	}
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	return err
}
