package temporalcli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/dustin/go-humanize"
	"github.com/fatih/color"
	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/temporalio/cli/cliext"
	"github.com/temporalio/cli/internal/printer"
	"github.com/temporalio/ui-server/v2/server/version"
	activitypb "go.temporal.io/api/activity/v1"
	"go.temporal.io/api/common/v1"
	commonpb "go.temporal.io/api/common/v1"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/api/failure/v1"
	"go.temporal.io/api/temporalnexus"
	"go.temporal.io/api/temporalproto"
	workflowpb "go.temporal.io/api/workflow/v1"
	"go.temporal.io/sdk/contrib/envconfig"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/server/common/headers"
	"golang.org/x/term"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Version is the value put as the default command version. This is often
// replaced at build time via ldflags.
var Version = "0.0.0-DEV"

type CommandContext struct {
	// This context is closed on interrupt
	context.Context
	Options                   CommandOptions
	DeprecatedEnvConfigValues map[string]map[string]string
	FlagsWithEnvVars          []*pflag.Flag

	// These values may not be available until after pre-run of main command
	Printer *printer.Printer
	// The logger is for the SDK and server. The CLI itself should print warnings or errors to
	// stderr but should not use logging.
	Logger                *slog.Logger
	JSONOutput            bool
	JSONShorthandPayloads bool

	// Is set to true if any command actually started running. This is a hack to workaround the fact
	// that cobra does not properly exit nonzero if an unknown command/subcommand is given.
	ActuallyRanCommand bool

	// Root/current command only set inside of pre-run
	RootCommand    *TemporalCommand
	CurrentCommand *cobra.Command
}

// useColorForStderr reports whether the connection error report should carry
// ANSI color. The explicit --color policy still wins, but "auto" follows the
// configured stderr writer rather than the process-wide color.NoColor, which
// fatih/color derives from os.Stdout. Without this, a run with a terminal
// stdout and a redirected stderr — or an embedder supplying its own buffer —
// receives escape sequences in captured output.
func (c *CommandContext) useColorForStderr() bool {
	if c.JSONOutput {
		return false
	}
	if c.RootCommand != nil {
		switch c.RootCommand.Color.Value {
		case "always":
			return true
		case "never":
			return false
		}
	}
	// color.NoColor still vetoes: it carries NO_COLOR, TERM=dumb, and the
	// "never" policy applied during pre-run.
	return !color.NoColor && isTerminalWriter(c.Options.Stderr)
}

func isTerminalWriter(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && isatty.IsTerminal(f.Fd())
}

type IOStreams struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

type CommandOptions struct {
	// IOStreams defaults to OS values.
	IOStreams

	// If empty, assumed to be os.Args[1:]
	Args []string
	// Deprecated `--env` and `--env-file` approach
	DeprecatedEnvConfig DeprecatedEnvConfig
	// If nil, [envconfig.EnvLookupOS] is used.
	EnvLookup envconfig.EnvLookup

	// Defaults to logging error then os.Exit(1)
	Fail func(error)

	AdditionalClientGRPCDialOptions []grpc.DialOption
}

type DeprecatedEnvConfig struct {
	// If unset, defaulted to $HOME/.config/temporalio/temporal.yaml
	EnvConfigFile string
	// If unset, attempts to extract --env from Args (which defaults to "default")
	EnvConfigName string
	// If true, does not do any env config reading
	DisableEnvConfig bool
}

// NewCommandContext creates a CommandContext for use by the rest of the CLI.
// Among other things, this parses the env config file and modifies
// options/flags according to the parameters set there.
//
// A CommandContext and CancelFunc are always returned, even in the event of an
// error; this is so the CommandContext can be used to print an appropriate
// error message.
func NewCommandContext(ctx context.Context, options CommandOptions) (*CommandContext, context.CancelFunc, error) {
	cctx := &CommandContext{Context: ctx, Options: options}
	if err := cctx.preprocessOptions(); err != nil {
		return cctx, func() {}, err
	}

	// Setup interrupt handler
	// Include SIGHUP to handle terminal disconnection gracefully
	// Without this, the process may hang when the terminal is closed
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	cctx.Context = ctx
	return cctx, stop, nil
}

const temporalEnv = "TEMPORAL_ENV"

func (c *CommandContext) preprocessOptions() error {
	if len(c.Options.Args) == 0 {
		c.Options.Args = os.Args[1:]
	}
	if c.Options.EnvLookup == nil {
		c.Options.EnvLookup = envconfig.EnvLookupOS
	}

	if c.Options.Stdin == nil {
		c.Options.Stdin = os.Stdin
	}
	if c.Options.Stdout == nil {
		c.Options.Stdout = os.Stdout
	}
	if c.Options.Stderr == nil {
		c.Options.Stderr = os.Stderr
	}

	// Setup default fail callback
	if c.Options.Fail == nil {
		c.Options.Fail = func(err error) {
			// If context is closed, say that the program was interrupted and ignore
			// the actual error
			if c.Err() != nil {
				err = fmt.Errorf("program interrupted")
			}
			if exitError, ok := errors.AsType[ExtensionNonZeroExit](err); ok {
				// An extension failed after being found and successfully started. Here we defer
				// to its own error handling logic, and just copy the exit code through.
				os.Exit(exitError.ExitCode())
			}
			if writeConnectionError(c.Options.Stderr, err, c.useColorForStderr()) {
				os.Exit(1)
			}
			fmt.Fprintf(c.Options.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
	}

	// Update options according to the env file. MUST BE DONE LAST.
	//
	// Why last?  Callers need the CommandContext to be usable no matter what,
	// because they rely on it to print errors even if env parsing fails.  In
	// that situation, we will return both the CommandContext AND an error.
	if !c.Options.DeprecatedEnvConfig.DisableEnvConfig {
		if c.Options.DeprecatedEnvConfig.EnvConfigFile == "" {
			// Default to --env-file, prefetched from CLI args
			for i, arg := range c.Options.Args {
				if arg == "--env-file" && i+1 < len(c.Options.Args) {
					c.Options.DeprecatedEnvConfig.EnvConfigFile = c.Options.Args[i+1]
				}
			}
			// Default to inside home dir
			if c.Options.DeprecatedEnvConfig.EnvConfigFile == "" {
				c.Options.DeprecatedEnvConfig.EnvConfigFile = defaultDeprecatedEnvConfigFile("temporalio", "temporal")
			}
		}

		if c.Options.DeprecatedEnvConfig.EnvConfigName == "" {
			c.Options.DeprecatedEnvConfig.EnvConfigName = "default"
			if envVal, _ := c.Options.EnvLookup.LookupEnv(temporalEnv); envVal != "" {
				c.Options.DeprecatedEnvConfig.EnvConfigName = envVal
			}
			// Default to --env, prefetched from CLI args
			for i, arg := range c.Options.Args {
				if arg == "--env" && i+1 < len(c.Options.Args) {
					c.Options.DeprecatedEnvConfig.EnvConfigName = c.Options.Args[i+1]
				}
			}
		}

		// Load env flags
		if c.Options.DeprecatedEnvConfig.EnvConfigFile != "" {
			var err error
			c.DeprecatedEnvConfigValues, err = readDeprecatedEnvConfigFile(c.Options.DeprecatedEnvConfig.EnvConfigFile)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

const flagEnvVarAnnotation = "__temporal_env_var"

func (c *CommandContext) BindFlagEnvVar(flag *pflag.Flag, envVar string) {
	if flag.Annotations == nil {
		flag.Annotations = map[string][]string{}
	}
	flag.Annotations[flagEnvVarAnnotation] = []string{envVar}
	c.FlagsWithEnvVars = append(c.FlagsWithEnvVars, flag)
}

func (c *CommandContext) MarshalFriendlyJSONPayloads(m *common.Payloads) (json.RawMessage, error) {
	if m == nil {
		return []byte("null"), nil
	}
	// Use one if there's one, otherwise just serialize whole thing
	if p := m.GetPayloads(); len(p) == 1 {
		return c.MarshalProtoJSON(p[0])
	}
	return c.MarshalProtoJSON(m)
}

// Starts with newline
func (c *CommandContext) MarshalFriendlyFailureBodyText(f *failure.Failure, indent string) (s string) {
	for f != nil {
		s += "\n" + indent + "Message: " + f.Message
		if f.StackTrace != "" {
			s += "\n" + indent + "StackTrace:\n" + indent + "    " +
				strings.Join(strings.Split(f.StackTrace, "\n"), "\n"+indent+"    ")
		}
		if f = f.Cause; f != nil {
			s += "\n" + indent + "Cause:"
			indent += "    "
		}
	}
	return
}

type countGroup interface {
	GetGroupValues() []*commonpb.Payload
	GetCount() int64
}

func printCountGroupsText(cctx *CommandContext, groups []countGroup) {
	for _, group := range groups {
		var valueStr string
		for _, payload := range group.GetGroupValues() {
			var value any
			if err := converter.GetDefaultDataConverter().FromPayload(payload, &value); err != nil {
				value = fmt.Sprintf("<failed converting: %v>", err)
			}
			if valueStr != "" {
				valueStr += ", "
			}
			valueStr += fmt.Sprintf("%v", value)
		}
		cctx.Printer.Printlnf("Group total: %v, values: %v", group.GetCount(), valueStr)
	}
}

func stripCountGroupMetadataType(groups []countGroup) {
	for _, group := range groups {
		for _, payload := range group.GetGroupValues() {
			delete(payload.GetMetadata(), "type")
		}
	}
}

// Takes payload shorthand into account, can use
// MarshalProtoJSONNoPayloadShorthand if needed
func (c *CommandContext) MarshalProtoJSON(m proto.Message) ([]byte, error) {
	return c.MarshalProtoJSONWithOptions(m, c.JSONShorthandPayloads)
}

func (c *CommandContext) MarshalProtoJSONWithOptions(m proto.Message, jsonShorthandPayloads bool) ([]byte, error) {
	opts := temporalproto.CustomJSONMarshalOptions{Indent: c.Printer.JSONIndent}
	if jsonShorthandPayloads {
		opts.Metadata = map[string]any{common.EnablePayloadShorthandMetadataKey: true}
	}
	return opts.Marshal(m)
}

func (c *CommandContext) UnmarshalProtoJSON(b []byte, m proto.Message) error {
	return UnmarshalProtoJSONWithOptions(b, m, c.JSONShorthandPayloads)
}

func UnmarshalProtoJSONWithOptions(b []byte, m proto.Message, jsonShorthandPayloads bool) error {
	opts := temporalproto.CustomJSONUnmarshalOptions{DiscardUnknown: true}
	if jsonShorthandPayloads {
		opts.Metadata = map[string]any{common.EnablePayloadShorthandMetadataKey: true}
	}
	return opts.Unmarshal(b, m)
}

// Set flag values from environment file & variables.
func (c *CommandContext) populateFlagsFromEnv(flags *pflag.FlagSet) error {
	if flags == nil {
		return nil
	}
	var flagErr error
	flags.VisitAll(func(flag *pflag.Flag) {
		// If the flag was already changed by the user, we don't overwrite
		if flagErr != nil || flag.Changed {
			return
		}
		// Env config first, then environ
		if v, ok := c.DeprecatedEnvConfigValues[c.Options.DeprecatedEnvConfig.EnvConfigName][flag.Name]; ok {
			if err := flag.Value.Set(v); err != nil {
				flagErr = fmt.Errorf("failed setting flag %v from config with value %v: %w", flag.Name, v, err)
				return
			}
			flag.Changed = true
		}
		if anns := flag.Annotations[flagEnvVarAnnotation]; len(anns) == 1 {
			if envVal, _ := c.Options.EnvLookup.LookupEnv(anns[0]); envVal != "" {
				if err := flag.Value.Set(envVal); err != nil {
					flagErr = fmt.Errorf("failed setting flag %v with env name %v and value %v: %w",
						flag.Name, anns[0], envVal, err)
					return
				}
				if flag.Changed {
					fmt.Fprintf(c.Options.Stderr,
						"Warning: env var %s overrode --env setting for flag --%s\n", anns[0], flag.Name)
				}
				flag.Changed = true
			}
		}
	})
	return flagErr
}

// Returns error if JSON output enabled
func (c *CommandContext) promptYes(message string, autoConfirm bool) (bool, error) {
	if c.JSONOutput && !autoConfirm {
		return false, fmt.Errorf("must bypass prompts when using JSON output")
	}
	c.Printer.Print(message, " ")
	if autoConfirm {
		c.Printer.Println("yes")
		return true, nil
	}
	line, _ := bufio.NewReader(c.Options.Stdin).ReadString('\n')
	line = strings.TrimSpace(strings.ToLower(line))
	return line == "y" || line == "yes", nil
}

// Returns error if JSON output enabled
func (c *CommandContext) promptString(message string, expected string, autoConfirm bool) (bool, error) {
	if c.JSONOutput && !autoConfirm {
		return false, fmt.Errorf("must bypass prompts when using JSON output")
	}
	c.Printer.Print(message, " ")
	if autoConfirm {
		c.Printer.Println(expected)
		return true, nil
	}
	line, _ := bufio.NewReader(c.Options.Stdin).ReadString('\n')
	line = strings.TrimSpace(line)
	return line == expected, nil
}

// Execute runs the Temporal CLI with the given context and options. This
// intentionally does not return an error but rather invokes Fail on the
// options.
func Execute(ctx context.Context, options CommandOptions) {
	// Create context and run. We always get a context and cancel func back even
	// if an error was returned. This is so we can use the context to print an
	// error message using the appropriate Fail() method, regardless of why the
	// failure occurred.
	//
	// (In most cases, an error here likely means a problem with the user's env
	// config file, or some other issue in their environment.)
	cctx, cancel, err := NewCommandContext(ctx, options)
	defer cancel()

	if err == nil {
		cmd := NewTemporalCommand(cctx)
		cmd.Command.SetArgs(cctx.Options.Args)
		cmd.Command.SetOut(cctx.Options.Stdout)
		cmd.Command.SetErr(cctx.Options.Stderr)

		// Try extension first.
		err, cctx.ActuallyRanCommand = tryExecuteExtension(cctx, cmd)
		if err != nil {
			cctx.Options.Fail(err)
			return
		}

		if !cctx.ActuallyRanCommand && len(cctx.Options.Args) > 0 && isCompletionCommand(cctx.Options.Args[0]) {
			// Completion was requested, but we didn't match an extension and delegate. Register all extension
			// commands so things like "temporal cl<TAB>" will expand to "temporal cloud"
			registerExtensionCommands(&cmd.Command)
		}

		// Run builtin command if no extension handled the command.
		if !cctx.ActuallyRanCommand {
			err = cmd.Command.ExecuteContext(cctx)
		}
	}

	if err != nil {
		// Either we failed to create the context, OR the command itself failed.
		// Either way, we need to print an error message.
		cctx.Options.Fail(err)
	}

	// If no command ever actually got run, exit nonzero with an error.  This is
	// an ugly hack to make sure that iff the user explicitly asked for help, we
	// exit with a zero error code.  (The other situation in which help is
	// printed is when the user invokes an unknown command--we still want a
	// non-zero exit in that case.)  We should revisit this if/when the
	// following Cobra issues get fixed:
	//
	// - https://github.com/spf13/cobra/issues/1156
	// - https://github.com/spf13/cobra/issues/706
	if !cctx.ActuallyRanCommand {
		zeroExitArgs := []string{"--help", "-h", "--version", "-v", "help"}
		if slices.ContainsFunc(cctx.Options.Args, func(a string) bool {
			return slices.Contains(zeroExitArgs, a)
		}) {
			return
		}
		cctx.Options.Fail(fmt.Errorf("unknown command"))
	}
}

// getUsageTemplate returns a custom usage template with proper flag wrapping.
// On the root command, global flags are hidden and a hint to "temporal options"
// is shown instead (similar to kubectl). On subcommands, local flags are shown
// normally and inherited flags are replaced with the same hint.
// The default template can be found here: https://github.com/spf13/cobra/blob/v1.9.1/command.go#L1937-L1966
func getUsageTemplate() string {
	// Get terminal width, default to 80 if unable to determine
	width := 80
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
		width = w
	}

	// Use width - 1 for wrapping to avoid edge cases
	flagWidth := width - 1

	// Custom template that uses FlagUsagesWrapped for proper indentation
	return fmt.Sprintf(`Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

Aliases:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

Examples:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

Available Commands:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

Additional Commands:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if and .HasAvailableLocalFlags .HasParent}}

Flags:
{{.LocalFlags.FlagUsagesWrapped %d | trimTrailingWhitespaces}}{{end}}{{if .HasHelpSubCommands}}

Additional help topics:{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}
  {{rpad .CommandPath .CommandPathPadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}

Use "{{.Root.Name}} options" for global and connection options.
`, flagWidth)
}

type flagRow struct {
	Flag        string `json:"flag"`
	Env         string `json:"env,omitempty"`
	Config      string `json:"config,omitempty"`
	Description string `json:"description"`
}

type flagRowNoConfig struct {
	Flag        string `json:"flag"`
	Env         string `json:"env,omitempty"`
	Description string `json:"description"`
}

// printFlagTable prints flags in a table using the existing printer package.
func printFlagTable(w io.Writer, flags *pflag.FlagSet) {
	p := &printer.Printer{Output: w}

	// Determine which columns are needed
	hasConfig := false
	flags.VisitAll(func(f *pflag.Flag) {
		_, _, config := parseFlagUsage(f.Usage)
		if config != "" {
			hasConfig = true
		}
	})

	// Collect rows
	var fullRows []flagRow
	var shortRows []flagRowNoConfig

	flags.VisitAll(func(f *pflag.Flag) {
		desc, env, config := parseFlagUsage(f.Usage)

		// Build flag name with short and type
		flag := "--" + f.Name
		if f.Shorthand != "" {
			flag += ", -" + f.Shorthand
		}
		if typ := f.Value.Type(); typ != "bool" {
			if typ == "stringArray" {
				typ = "string[]"
			}
			flag += " " + typ
		}

		// Add default if non-empty
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" && f.DefValue != "0s" && f.DefValue != "[]" {
			desc += " (default " + f.DefValue + ")"
		}

		fullRows = append(fullRows, flagRow{Flag: flag, Env: env, Config: config, Description: desc})
		shortRows = append(shortRows, flagRowNoConfig{Flag: flag, Env: env, Description: desc})
	})

	opts := printer.StructuredOptions{Table: &printer.TableOptions{}}
	if hasConfig {
		_ = p.PrintStructured(fullRows, opts)
	} else {
		_ = p.PrintStructured(shortRows, opts)
	}
}

// parseFlagUsage extracts the base description, env var, and config key
// from a flag usage string. It looks for "Env: VALUE." and "Config: VALUE."
// suffixes that were added by the code generator.
//
// Env var values never contain dots, so we split on the first dot.
// Config key values may contain dots (e.g. "tls.server_name"), so we
// split on the last dot.
func parseFlagUsage(usage string) (desc, env, config string) {
	desc = usage
	// Extract config first (uses last dot) since it may appear after env
	if i := strings.Index(desc, " Config: "); i >= 0 {
		rest := desc[i+9:]
		if j := strings.LastIndex(rest, "."); j >= 0 {
			config = rest[:j]
			desc = strings.TrimSpace(desc[:i] + rest[j+1:])
		}
	}
	// Extract env (uses first dot since env vars have no dots)
	if i := strings.Index(desc, " Env: "); i >= 0 {
		rest := desc[i+6:]
		if j := strings.Index(rest, "."); j >= 0 {
			env = rest[:j]
			desc = strings.TrimSpace(desc[:i] + rest[j+1:])
		}
	}
	return
}

func (c *TemporalCommand) initCommand(cctx *CommandContext) {
	c.Command.Version = VersionString()

	// Bind TEMPORAL_ENV environment variable to --env flag
	cctx.BindFlagEnvVar(c.Command.PersistentFlags().Lookup("env"), "TEMPORAL_ENV")

	// Set custom usage template with proper flag wrapping
	c.Command.SetUsageTemplate(getUsageTemplate())

	// Customize the built-in help command to support --all/-a for listing extensions
	customizeHelpCommand(&c.Command)

	// Add "options" command to list global and connection flags (similar to kubectl options)
	c.Command.AddCommand(&cobra.Command{
		Use:   "options",
		Short: "Print global and connection options inherited by all commands",
		Long:  "Print the list of global and connection flags available across commands.",
		Run: func(cmd *cobra.Command, args []string) {
			w := cmd.OutOrStdout()
			var commonOpts cliext.CommonOptions
			fmt.Fprintln(w, "Global options")
			fmt.Fprintln(w)
			fmt.Fprint(w, commonOpts.Description())
			fmt.Fprintln(w)
			printFlagTable(w, cmd.Root().PersistentFlags())
			fmt.Fprintln(w)
			var clientOpts cliext.ClientOptions
			fmt.Fprintln(w, "Connection options")
			fmt.Fprintln(w)
			fmt.Fprint(w, clientOpts.Description())
			fmt.Fprintln(w)
			connFlags := pflag.NewFlagSet("connection", pflag.ContinueOnError)
			clientOpts.BuildFlags(connFlags)
			printFlagTable(w, connFlags)
		},
	})

	// Unfortunately color is a global option, so we can set in pre-run but we
	// must unset in post-run
	origNoColor := color.NoColor
	c.Command.PersistentPreRunE = func(cmd *cobra.Command, args []string) error {
		// Set command
		cctx.CurrentCommand = cmd
		// Populate environ. We will make the error return here which will cause
		// usage to be printed.
		if err := cctx.populateFlagsFromEnv(cmd.Flags()); err != nil {
			return err
		}

		// Default color.NoColor global is equivalent to "auto" so only override if
		// never or always
		if c.Color.Value == "never" || c.Color.Value == "always" {
			color.NoColor = c.Color.Value == "never"
		}

		res := c.preRun(cctx)

		// Always disable color if JSON output is on (must be run after preRun so JSONOutput is set)
		if cctx.JSONOutput {
			color.NoColor = true
		}
		cctx.ActuallyRanCommand = true

		// Print deprecation warning to stderr so it doesn't break JSON output
		if msg, ok := cmd.Annotations["deprecationWarning"]; ok {
			fmt.Fprintf(cctx.Options.Stderr, "warning: %s\n", strings.ToLower(strings.TrimRight(msg, ".")))
		}

		if cctx.Options.DeprecatedEnvConfig.EnvConfigName != "default" {
			if _, ok := cctx.DeprecatedEnvConfigValues[cctx.Options.DeprecatedEnvConfig.EnvConfigName]; !ok {
				if _, ok := cmd.Annotations["ignoresMissingEnv"]; !ok {
					// stfu about help output
					cmd.SilenceErrors = true
					cmd.SilenceUsage = true
					return fmt.Errorf("environment %q not found", cctx.Options.DeprecatedEnvConfig.EnvConfigName)
				}
			}
		}
		return res
	}
	c.Command.PersistentPostRun = func(*cobra.Command, []string) {
		color.NoColor = origNoColor
	}
}

var buildInfo string

func VersionString() string {
	// To add build-time information to the version string, use
	// go build -ldflags "-X github.com/temporalio/cli/internal.buildInfo=<MyString>"
	bi := buildInfo
	if bi != "" {
		bi = fmt.Sprintf(", %s", bi)
	}
	return fmt.Sprintf("%s (Server %s, UI %s%s)", Version, headers.ServerVersion, version.UIVersion, bi)
}

func (c *TemporalCommand) preRun(cctx *CommandContext) error {
	// Set this command as the root
	cctx.RootCommand = c

	// Configure logger if not already on context
	if cctx.Logger == nil {
		var err error
		cctx.Logger, err = cliext.NewLogger(c.CommonOptions, cctx.Options.Stderr)
		if err != nil {
			return err
		}
	}

	// Configure printer if not already on context
	cctx.JSONOutput = c.Output.Value == "json" || c.Output.Value == "jsonl"
	// Only indent JSON if not jsonl
	var jsonIndent string
	if c.Output.Value == "json" {
		jsonIndent = "  "
	}
	if cctx.Printer == nil {
		printerOutput := cctx.Options.Stdout
		// Disable printer by making writer noop if "none" chosen
		if c.Output.Value == "none" {
			printerOutput = nopWriter{}
		}
		cctx.Printer = &printer.Printer{
			Output:               printerOutput,
			JSON:                 cctx.JSONOutput,
			JSONIndent:           jsonIndent,
			JSONPayloadShorthand: !c.NoJsonShorthandPayloads,
		}
		switch c.TimeFormat.Value {
		case "iso":
			cctx.Printer.FormatTime = func(t time.Time) string { return t.Format(time.RFC3339) }
		case "raw":
			cctx.Printer.FormatTime = func(t time.Time) string { return fmt.Sprintf("%v", t) }
		case "relative":
			cctx.Printer.FormatTime = humanize.Time
		default:
			return fmt.Errorf("invalid time format %q", c.TimeFormat.Value)
		}
	}
	cctx.JSONShorthandPayloads = !c.NoJsonShorthandPayloads
	if c.CommandTimeout.Duration() > 0 {
		cctx.Context, _ = context.WithTimeoutCause(
			cctx.Context,
			c.CommandTimeout.Duration(),
			fmt.Errorf("command timed out after %v", c.CommandTimeout.Duration()),
		)
	}
	return nil
}

func aliasNormalizer(aliases map[string]string) func(f *pflag.FlagSet, name string) pflag.NormalizedName {
	return func(f *pflag.FlagSet, name string) pflag.NormalizedName {
		if actual := aliases[name]; actual != "" {
			name = actual
		}
		return pflag.NormalizedName(name)
	}
}

func timestampToTime(t *timestamppb.Timestamp) time.Time {
	if t == nil {
		return time.Time{}
	}
	return t.AsTime()
}

// nexusLinkStrings converts Temporal common links into their Nexus link URL
// string representations, skipping any link variant that has no Nexus
// equivalent. The conversion helpers live in go.temporal.io/api/temporalnexus
// (previously in the Go SDK's temporalnexus package).
func nexusLinkStrings(links []*commonpb.Link) []string {
	var out []string
	for _, link := range links {
		if nexusLink, ok := temporalnexus.CommonLinkToNexusLink(link); ok {
			out = append(out, nexusLink.GetUrl())
		}
	}
	return out
}

// printLinks renders Temporal common links as a standalone Nexus links section.
// Nothing is printed when none of the links have a Nexus representation.
func printLinks(cctx *CommandContext, links []*commonpb.Link) error {
	urls := nexusLinkStrings(links)
	if len(urls) == 0 {
		return nil
	}
	rows := make([]struct {
		Link string
	}, len(urls))
	for i, url := range urls {
		rows[i].Link = url
	}
	cctx.Printer.Println()
	cctx.Printer.Println(color.MagentaString("Links: %v", len(urls)))
	cctx.Printer.Println()
	return cctx.Printer.PrintStructured(rows, printer.StructuredOptions{})
}

// callbackInfoForPrint is the subset of accessors shared by workflow.v1.CallbackInfo
// and callback.v1.CallbackInfo (the latter nested inside activity.v1.CallbackInfo).
// It lets the workflow and activity describe commands render callbacks through a
// single code path (printCallbacks).
type callbackInfoForPrint interface {
	GetCallback() *commonpb.Callback
	GetState() enums.CallbackState
	GetAttempt() int32
	GetRegistrationTime() *timestamppb.Timestamp
	GetNextAttemptScheduleTime() *timestamppb.Timestamp
	GetLastAttemptCompleteTime() *timestamppb.Timestamp
	GetLastAttemptFailure() *failure.Failure
	GetBlockedReason() string
}

type callbackForPrint interface {
	*workflowpb.CallbackInfo | *activitypb.CallbackInfo
}

func normalizeCallbackForPrint[T callbackForPrint](cb T) (callbackInfoForPrint, string) {
	switch cb := any(cb).(type) {
	case *workflowpb.CallbackInfo:
		trigger := "Unknown"
		if cb.GetTrigger().GetWorkflowClosed() != nil {
			trigger = "WorkflowClosed"
		}
		return cb, trigger
	case *activitypb.CallbackInfo:
		trigger := "Unknown"
		if cb.GetTrigger().GetActivityClosed() != nil {
			trigger = "ActivityClosed"
		}
		return cb.GetInfo(), trigger
	default:
		panic("unsupported callback type")
	}
}

// printCallbacks renders the "Callbacks: N" section shared by the workflow and
// activity describe commands. Nothing is printed when there are no callbacks.
// This is only reached for text output; JSON output prints the raw describe
// response instead.
func printCallbacks[T callbackForPrint](cctx *CommandContext, callbacks []T) error {
	if len(callbacks) == 0 {
		return nil
	}
	rows := make([]struct {
		URL                     string
		Links                   []string `cli:",cardOmitEmpty"`
		Trigger                 string
		State                   enums.CallbackState
		Attempt                 int32
		RegistrationTime        time.Time `cli:",cardOmitEmpty"`
		NextAttemptScheduleTime time.Time `cli:",cardOmitEmpty"`
		LastAttemptCompleteTime time.Time `cli:",cardOmitEmpty"`
		BlockedReason           string    `cli:",cardOmitEmpty"`
		LastAttemptFailure      string    `cli:",cardOmitEmpty"`
	}, len(callbacks))
	for i, cb := range callbacks {
		ci, trigger := normalizeCallbackForPrint(cb)
		rows[i].URL = ci.GetCallback().GetNexus().GetUrl()
		rows[i].Links = nexusLinkStrings(ci.GetCallback().GetLinks())
		rows[i].Trigger = trigger
		rows[i].State = ci.GetState()
		rows[i].Attempt = ci.GetAttempt()
		rows[i].RegistrationTime = timestampToTime(ci.GetRegistrationTime())
		rows[i].NextAttemptScheduleTime = timestampToTime(ci.GetNextAttemptScheduleTime())
		rows[i].LastAttemptCompleteTime = timestampToTime(ci.GetLastAttemptCompleteTime())
		rows[i].BlockedReason = ci.GetBlockedReason()
		if f := ci.GetLastAttemptFailure(); f != nil {
			rows[i].LastAttemptFailure = cctx.MarshalFriendlyFailureBodyText(f, "    ")
		}
	}
	cctx.Printer.Println()
	cctx.Printer.Println(color.MagentaString("Callbacks: %v", len(callbacks)))
	cctx.Printer.Println()
	return cctx.Printer.PrintStructured(rows, printer.StructuredOptions{})
}

type nopWriter struct{}

func (nopWriter) Write(b []byte) (int, error) { return len(b), nil }

type structuredError struct {
	Message string `json:"message"`
	Type    string `json:"type,omitempty"`
	Details any    `json:"details,omitempty"`
}

func fromApplicationError(err *temporal.ApplicationError) (*structuredError, error) {
	var deets any
	if err := err.Details(&deets); err != nil && !errors.Is(err, temporal.ErrNoData) {
		return nil, err
	}
	return &structuredError{
		Message: err.Error(),
		Type:    err.Type(),
		Details: deets,
	}, nil
}

func encodeMapToPayloads(in map[string]any) (map[string]*commonpb.Payload, error) {
	if len(in) == 0 {
		return nil, nil
	}
	// search attributes always use default dataconverter
	dc := converter.GetDefaultDataConverter()
	out := make(map[string]*commonpb.Payload, len(in))
	for key, val := range in {
		payload, err := dc.ToPayload(val)
		if err != nil {
			return nil, err
		}
		out[key] = payload
	}
	return out, nil
}

type overrideDisplayTypeFlagValue struct {
	pflag.Value
	displayType string
}

func (o *overrideDisplayTypeFlagValue) Type() string {
	return o.displayType
}

func overrideFlagDisplayType(flag *pflag.Flag, displayType string) {
	flag.Value = &overrideDisplayTypeFlagValue{Value: flag.Value, displayType: displayType}
}

// effectiveListPageSize bounds the server request page size to limit when limit is
// positive and pageSize is unset (0) or exceeds limit.
func effectiveListPageSize(limit, pageSize int) int32 {
	if limit > 0 && (pageSize == 0 || limit < pageSize) {
		return int32(limit)
	}
	return int32(pageSize)
}
