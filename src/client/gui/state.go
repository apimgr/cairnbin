//go:build !freebsd && !netbsd && !openbsd

package gui

import (
	"github.com/gogpu/ui/app"
	"github.com/gogpu/ui/core/textfield"

	"github.com/apimgr/cairnbin/src/client/setup"
)

// Config carries the resolved client settings the GUI needs at launch.
type Config struct {
	Server       string
	APIVersion   string
	Token        string
	Lang         string
	SaveURL      func(string) error
	TestSetup    func(string, string) (setup.ServerInfo, error)
	SaveSetup    func(setup.Options) error
	SetAutostart func(bool) error
	CfgPath      string
	Theme        string
}

// guiState holds the mutable data and widget references for the shared screens.
type guiState struct {
	app    *app.App
	config *Config
	close  func()

	serverField  *textfield.Widget
	tokenField   *textfield.Widget
	setupErr     string
	setupInfo    setup.ServerInfo
	saveConfig   bool
	setDefault   bool
	startOnLogin bool

	pastes  []PasteListItem
	listErr string

	deleteField  *textfield.Widget
	selectedID   string
	selectedBody string
	detailErr    string
	deleting     bool
}

const (
	listPage     = 1
	listPageSize = 50
)
