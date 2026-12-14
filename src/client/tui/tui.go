// Package tui provides the bubbletea-based interactive TUI for cairnbin-cli.
//
// Entry point: Run(cfg) launches the program. The main Model dispatches to
// sub-models (setup, list, detail) based on the current state.
package tui

import (
	"strings"

	"github.com/apimgr/cairnbin/src/common/banner"
	"github.com/apimgr/cairnbin/src/common/terminal"
	"github.com/apimgr/cairnbin/src/common/theme"
	tea "github.com/charmbracelet/bubbletea"
)

// state represents which screen is currently active.
type state int

const (
	// server URL setup wizard
	stateSetup state = iota
	// paste list view
	stateListing
	// paste detail view
	stateDetail
	// help overlay (shown on top of the current view)
	stateHelp
)

// ClientConfig is passed from main.go to tui.Run.
type ClientConfig struct {
	// BinaryName and Version are the resolved executable and build identity for the TUI header.
	BinaryName string
	Version    string
	// Server is the base URL of the cairnbin server (may be empty on first run).
	Server string
	// APIVersion is the remote server's configured API version segment.
	APIVersion string
	// Token is the optional API token used by setup and subsequent API requests.
	Token string
	// Lang is the resolved Accept-Language locale string.
	Lang string
	// SaveURL persists a newly configured server URL to cli.yml.
	SaveURL func(string) error
	// TestSetup validates the server and optional API token before configuration changes.
	TestSetup func(string, string) (SetupServerInfo, error)
	// SaveSetup receives the connection and persistence options selected by the user.
	SaveSetup func(SetupOptions) error
	// CfgPath is the path to cli.yml (used for display in setup prompts).
	CfgPath string
	// Theme is the resolved tui.theme value from cli.yml ("dark", "light",
	// or "system"). Empty defaults to dark (AI.md "CLI Theme Configuration").
	Theme string
	// Mouse enables Bubble Tea mouse events when configured.
	Mouse bool
	// Unicode selects Unicode UI symbols; false renders ASCII fallbacks.
	Unicode bool
}

// Model is the root bubbletea model for the TUI.
type Model struct {
	cfg       ClientConfig
	state     state
	prevState state

	width  int
	height int
	mode   terminal.SizeMode
	styles TUIStyles

	// Sub-models.
	setup  setupModel
	list   listModel
	detail detailModel
}

// checkServerURL returns true when a valid server URL is configured.
func checkServerURL(server string) bool {
	return strings.HasPrefix(server, "http://") || strings.HasPrefix(server, "https://")
}

// Run initialises and starts the bubbletea program.
func Run(cfg ClientConfig) error {
	SetAPIVersion(cfg.APIVersion)
	m := newModel(cfg)
	opts := []tea.ProgramOption{tea.WithAltScreen()}
	if cfg.Mouse {
		opts = append(opts, tea.WithMouseCellMotion())
	}
	p := tea.NewProgram(m, opts...)
	_, err := p.Run()
	return err
}

// newModel builds the initial Model and chooses the starting state.
func newModel(cfg ClientConfig) Model {
	setUILang(cfg.Lang)
	// Resolve dark/light/system per AI.md "CLI Theme Configuration" —
	// GetTerminalPalette handles system detection through COLORFGBG.
	CurrentTheme = theme.GetTerminalPalette(cfg.Theme)
	useUnicode = currentDisplayEnv(cfg.Unicode).SupportsUnicode()
	styles := StylesFromTerminalPalette(CurrentTheme)
	ts := terminal.GetTerminalSize()

	m := Model{
		cfg:    cfg,
		width:  ts.Cols,
		height: ts.Rows,
		mode:   ts.Mode,
		styles: styles,
	}

	if !checkServerURL(cfg.Server) {
		m.state = stateSetup
		m.setup = newSetupWizard(cfg.Server, cfg.Token, true, false, cfg.TestSetup, cfg.SaveSetup)
		if cfg.TestSetup == nil && cfg.SaveSetup == nil {
			m.setup.saveURL = cfg.SaveURL
		}
	} else {
		m.state = stateListing
		var cmd tea.Cmd
		m.list, cmd = newListModelWithToken(cfg.Server, cfg.Lang, cfg.Token)
		// cmd is consumed in Init.
		_ = cmd
	}
	return m
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd {
	if m.state == stateListing {
		return m.list.loadCmd()
	}
	return nil
}

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		// Recalculate size mode from new dimensions via GetTerminalSize override;
		// since we can't call the unexported calculateMode directly, we derive
		// the mode from the TerminalSize lookup table embedded in SizeMode methods.
		m.mode = sizeMode(msg.Width, msg.Height)
		m.detail.resize(msg.Width, msg.Height)
		return m, nil

	case tea.KeyMsg:
		// Global keys handled first.
		switch msg.String() {
		case "ctrl+c", "q":
			// In search mode, q types a character instead of quitting.
			if m.state == stateListing && m.list.searching {
				break
			}
			return m, tea.Quit
		case "?":
			if m.state == stateHelp {
				m.state = m.prevState
			} else {
				m.prevState = m.state
				m.state = stateHelp
			}
			return m, nil
		case "esc":
			return m.handleEsc()
		}

	// Setup wizard: URL saved — move to listing.
	case serverURLSavedMsg:
		m.cfg.Server = msg.options.Server
		if m.cfg.Server == "" {
			m.cfg.Server = msg.url
		}
		m.cfg.Token = msg.options.Token
		m.setup.info = msg.info
		m.state = stateListing
		var cmd tea.Cmd
		m.list, cmd = newListModelWithToken(m.cfg.Server, m.cfg.Lang, m.cfg.Token)
		return m, cmd

	// Setup wizard: save error — display it in setup.
	case serverURLErrorMsg:
		m.setup.err = tf("setup_save_failed", "error", msg.err)
		return m, nil

	case setupTestErrorMsg:
		m.setup.err = tf("setup_test_failed", "error", msg.err)
		return m, nil

	case serverSetupTestedMsg:
		m.setup.info = msg.info
		m.setup.err = ""
		return m, nil

	// List view: pastes loaded.
	case pastesLoadedMsg:
		var cmd tea.Cmd
		m.list, cmd = m.list.update(msg)
		return m, cmd

	// Detail view: paste raw content loaded.
	case pasteRawMsg:
		var cmd tea.Cmd
		m.detail, cmd = m.detail.update(msg)
		return m, cmd

	// Detail view: delete result.
	case pasteDeletedMsg:
		var cmd tea.Cmd
		m.detail, cmd = m.detail.update(msg)
		return m, cmd

	case pasteDeleteErrMsg:
		var cmd tea.Cmd
		m.detail, cmd = m.detail.update(msg)
		return m, cmd
	}

	// Delegate to the active sub-model.
	return m.delegateUpdate(msg)
}

// delegateUpdate routes unhandled messages to the active sub-model.
func (m Model) delegateUpdate(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m.state {
	case stateSetup:
		var cmd tea.Cmd
		m.setup, cmd = m.setup.update(msg)
		return m, cmd

	case stateListing:
		prevList := m.list
		var cmd tea.Cmd
		m.list, cmd = m.list.update(msg)

		// Check if Enter was pressed to open detail.
		if keyMsg, ok := msg.(tea.KeyMsg); ok && keyMsg.Type == tea.KeyEnter && !prevList.searching {
			if item := prevList.selectedItem(); item != nil {
				var loadCmd tea.Cmd
				m.detail, loadCmd = newDetailModelWithToken(m.cfg.Server, m.cfg.Lang, m.cfg.Token, item.ID, m.width, m.height)
				m.state = stateDetail
				return m, loadCmd
			}
		}
		return m, cmd

	case stateDetail:
		var cmd tea.Cmd
		m.detail, cmd = m.detail.update(msg)
		return m, cmd

	case stateHelp:
		// Help is an overlay; no sub-model update.
		return m, nil
	}
	return m, nil
}

// handleEsc navigates backward from the current state.
func (m Model) handleEsc() (tea.Model, tea.Cmd) {
	switch m.state {
	case stateHelp:
		m.state = m.prevState
	case stateDetail:
		m.state = stateListing
	case stateListing:
		if m.list.searching {
			m.list.searching = false
			m.list.searchQuery = ""
			m.list.applySearch()
		}
	}
	return m, nil
}

// View implements tea.Model.
func (m Model) View() string {
	var view string
	switch m.state {
	case stateSetup:
		view = m.viewSetup()
	case stateListing:
		view = m.viewListing()
	case stateDetail:
		view = m.viewDetail()
	case stateHelp:
		view = m.viewHelpOverlay()
	}
	if !useUnicode {
		return asciiSymbols(view)
	}
	return view
}

// viewSetup renders the setup wizard centred on screen.
func (m Model) viewSetup() string {
	header := m.clientHeader()
	content := m.setup.view(m.styles)
	lines := strings.Split(content, "\n")
	contentH := len(lines)
	headerH := strings.Count(header, "\n")
	top := (m.height - headerH - contentH) / 2
	if top < 0 {
		top = 0
	}
	return strings.TrimSuffix(header, "\n") + "\n" + strings.Repeat("\n", top) + content
}

// viewListing renders the header + list view + help line.
func (m Model) viewListing() string {
	header := m.clientHeader()
	listContent := m.list.view(m.styles, m.width, m.height-6, m.mode)
	helpLine := m.styles.Help.Render(helpLineForMode(m.mode))
	return strings.TrimSuffix(header, "\n") + "\n" + listContent + "\n" + helpLine
}

func (m Model) clientHeader() string {
	binaryName := m.cfg.BinaryName
	if binaryName == "" {
		binaryName = "cairnbin-cli"
	}
	version := m.cfg.Version
	if version == "" {
		version = clientVersion
	}
	header := banner.RenderAtWidthForTerminal(banner.Banner{
		Groups: [][]banner.Line{{
			{Icon: "🚀", Plain: binaryName + ": " + version, Fancy: "🚀 " + binaryName + ": 📦 " + version},
			{Icon: "📡", Plain: "server: " + m.cfg.Server},
		}},
		Micro: strings.TrimSpace(binaryName + " " + m.cfg.Server),
	}, m.width)
	return header
}

// viewDetail renders the paste detail with the shared client header.
func (m Model) viewDetail() string {
	return strings.TrimSuffix(m.clientHeader(), "\n") + "\n" + m.detail.view(m.styles, m.width)
}

// viewHelpOverlay renders the help overlay on top of the current background view.
func (m Model) viewHelpOverlay() string {
	bg := ""
	switch m.prevState {
	case stateListing:
		bg = m.viewListing()
	case stateDetail:
		bg = m.viewDetail()
	}
	bgLines := strings.Split(bg, "\n")

	overlay := viewHelp(m.styles, m.width, m.height)
	overlayLines := strings.Split(overlay, "\n")

	// Place the overlay starting at row 2 of the background.
	startRow := 2
	for i, ol := range overlayLines {
		row := startRow + i
		if row < len(bgLines) {
			bgLines[row] = ol
		} else {
			bgLines = append(bgLines, ol)
		}
	}
	return strings.Join(bgLines, "\n")
}
