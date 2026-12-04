// Package cmd contains all cobra subcommands for the nn CLI.
package cmd

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/spf13/cobra"

	"github.com/jaresty/nn/internal/backend"
	"github.com/jaresty/nn/internal/backend/gitlocal"
	"github.com/jaresty/nn/internal/config"
)

// rootState holds resolved runtime state shared by all subcommands.
type rootState struct {
	writerHeld  bool // scoped to one command execution, never shared between roots
	notebookDir string
	notebook    string // --notebook flag; overrides $NN_NOTEBOOK
	backend     backend.Backend
}

// NewRootCmd creates a fresh root command. cfgFile overrides the default config path.
func NewRootCmd(cfgFile string) *cobra.Command {
	state := &rootState{}

	root := &cobra.Command{
		Use:   "nn",
		Short: "LLM-driven Zettelkasten CLI",
		Long: `nn — LLM-driven Zettelkasten CLI

Workflow guidance is embedded in the binary:
  nn guide           list available topics
  nn guide ref       type selection, command reference, linking conventions
  nn guide workflow  full agentic workflow with session-start protocol loading`,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return initState(cmd, state, cfgFile)
		},
	}

	root.PersistentFlags().StringVar(&state.notebook, "notebook", "", "Select a named notebook from config (overrides $NN_NOTEBOOK)")

	registerNoteCommands(root, state, cfgFile)
	registerGraphCommands(root, state)
	registerWorkflowCommands(root, state)
	registerIntegrationCommands(root, state)
	wrapNotebookCommands(root, state)
	return root
}

// Notebook transactions serialize cooperating CLI writers across config directories.
// gitlocal's inner lock still protects its own config-scoped queue and Git operations.
func (s *rootState) writeTransaction(guarded bool, run func() error) error {
	if s.writerHeld || s.notebookDir == "" {
		return run()
	}
	return withNotebookLock(s.notebookDir, guarded, func() error { s.writerHeld = true; defer func() { s.writerHeld = false }(); return run() })
}

// Commands that collect interactive input establish the transaction at their write site instead.
func notebookWriter(c *cobra.Command) bool {
	flag := func(n string) bool { v, _ := c.Flags().GetBool(n); return v }
	switch c.CommandPath() {
	case "nn new":
		return !flag("from-stdin") && (flag("no-edit") || !isTTYFn())
	case "nn update":
		return !flag("stdin") && (flag("no-edit") || !isTTYFn())
	case "nn delete":
		return !flag("from-stdin")
	case "nn graph apply":
		return flag("commit") && !flag("dry-run")
	case "nn check":
		return flag("set-representation")
	case "nn remind":
		return !c.Flags().Changed("find")
	case "nn review apply", "nn review expiry-apply", "nn bulk-new", "nn bulk-update", "nn link", "nn link set-type", "nn unlink", "nn bulk-link", "nn bulk-unlink", "nn update-link", "nn bulk-update-link", "nn restore", "nn todo reopen", "nn todo set", "nn capture", "nn transcript receipt":
		return true
	}
	// A standalone transaction supplied by an embedder is a writer unless it
	// is the actual nn root. Registered read subcommands never take this path.
	return c.Parent() == nil && c.Name() != "nn"
}

func wrapNotebookCommands(c *cobra.Command, s *rootState) {
	if c.RunE == nil && c.Run != nil {
		run := c.Run
		c.Run = nil
		c.RunE = func(cmd *cobra.Command, args []string) error { run(cmd, args); return nil }
	}
	if fn := c.RunE; fn != nil {
		c.RunE = func(cmd *cobra.Command, args []string) error {
			if !notebookWriter(cmd) {
				return fn(cmd, args)
			}
			return s.writeTransaction(cmd.CommandPath() == "nn review apply" || cmd.CommandPath() == "nn review expiry-apply", func() error { return fn(cmd, args) })
		}
	}
	for _, child := range c.Commands() {
		wrapNotebookCommands(child, s)
	}
}

func registerNoteCommands(root *cobra.Command, state *rootState, cfgFile string) {
	root.AddCommand(
		newInitCmd(cfgFile),
		newNewCmd(state),
		newShowCmd(state),
		newReadCmd(state),
		newReadContextCmd(state),
		newGrepCmd(state),
		newListCmd(state),
		newSearchCmd(state),
		newLinkCmd(state),
		newBulkNewCmd(state),
		newBulkUpdateCmd(state),
		newBulkLinkCmd(state),
		newBulkUnlinkCmd(state),
		newUpdateLinkCmd(state),
		newBulkUpdateLinkCmd(state),
		newUnlinkCmd(state),
	)
}

func registerGraphCommands(root *cobra.Command, state *rootState) {
	root.AddCommand(
		newGraphCmd(state),
		newLinksCmd(state),
		newBacklinksCmd(state),
		newStatusCmd(state),
		newPathCmd(state),
		newClustersCmd(state),
		newAstCmd(state),
		newTeeCmd(state),
		newShufCmd(state),
		newTraceCmd(state),
	)
}

func registerWorkflowCommands(root *cobra.Command, state *rootState) {
	root.AddCommand(
		newTodoCmd(state),
		newRemindCmd(state),
		newUpdateCmd(state),
		newPromoteCmd(state),
		newCheckCmd(state),
		newRulesCmd(state),
		newExplainLinkCmd(state),
		newDeleteCmd(state),
		newRandomCmd(state),
		newTagsCmd(state),
		newSuggestLinksCmd(state),
		newSuggestTagsCmd(state),
		newReviewCmd(state),
		newGapCmd(state),
		newIndexCmd(state),
		newCaptureCmd(state),
	)
}

func registerIntegrationCommands(root *cobra.Command, state *rootState) {
	root.AddCommand(
		newMediaCmd(state, newProductionMediaService()),
		newTranscriptCmd(state),
		newSkillsCmd(),
		newInstallCmd(),
		newInstallSkillsCmd(),
		newInstallHooksCmd(),
		newInstallExtensionsCmd(),
		newGuideCmd(),
		newLogCmd(state),
		newRestoreCmd(state),
		newFetchCmd(state),
		newSearchWebCmd(state),
		newAskCmd(state),
	)
}

// NewRootCmdForTest creates a root command wired to the given config file path.
// Exported for use in tests within the cmd_test package.
func NewRootCmdForTest(cfgFile string) *cobra.Command {
	return NewRootCmd(cfgFile)
}

// initState resolves the notebook directory and initialises the backend.
func initState(cmd *cobra.Command, state *rootState, cfgFile string) error {
	if cmd.Parent() != nil && cmd.Parent().Name() == "media" {
		return nil
	}
	// These commands manage config/skills and don't need a notebook. `ask` is
	// note-agnostic at the boundary (ADR-0020) — it collects human feedback to a
	// session path and does not read or write the notebook — so it runs without
	// a config too.
	switch cmd.Name() {
	case "install-skills", "install-hooks", "install-extensions", "install", "init", "skills", "ask":
		return nil
	}

	nbName := state.notebook
	if nbName == "" {
		nbName = os.Getenv("NN_NOTEBOOK")
	}
	if cfgFile == "" {
		cfgFile = defaultConfigPath()
	}

	cfg, err := config.Load(cfgFile)
	if err != nil {
		if os.IsNotExist(err) || isNotExistWrapped(err) {
			return fmt.Errorf("no config found at %s — run `nn init --path <notebook-dir>` to get started", cfgFile)
		}
		return fmt.Errorf("load config: %w", err)
	}
	nb, err := cfg.Notebook(nbName)
	if err != nil {
		return fmt.Errorf("resolve notebook: %w", err)
	}

	b, err := gitlocal.New(nb.Path)
	if err != nil {
		return fmt.Errorf("open notebook %q: %w", nb.Path, err)
	}

	state.notebookDir = nb.Path
	state.backend = b
	return nil
}

// defaultConfigPath returns the resolved path to the nn config file.
func defaultConfigPath() string {
	return config.DefaultConfigPath()
}

// outWriter returns the command's output writer.
func outWriter(cmd *cobra.Command) io.Writer {
	return cmd.OutOrStdout()
}

// isNotExistWrapped reports whether err wraps a not-exist error (e.g. from config.Load).
func isNotExistWrapped(err error) bool {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return os.IsNotExist(pathErr)
	}
	return false
}
