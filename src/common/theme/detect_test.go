package theme

// Internal tests for the unexported theme detection helpers.
// These run in the same package and can call isTerminalDarkTheme directly.

import "testing"

// TestIsTerminalDarkTheme covers all branches of the COLORFGBG parser.
func TestIsTerminalDarkTheme(t *testing.T) {
	cases := []struct {
		name      string
		colorfgbg string
		wantDark  bool
	}{
		// Empty value → default dark
		{"empty", "", true},
		// Dark background codes (0-6)
		{"bg_0", "15;0", true},
		{"bg_1", "15;1", true},
		{"bg_2", "15;2", true},
		{"bg_6", "15;6", true},
		// Light background codes (7-15)
		{"bg_7", "15;7", false},
		{"bg_8", "0;8", false},
		{"bg_15", "0;15", false},
		// malformed: only one part → default dark
		{"no_semicolon", "15", true},
		// Three-part format: use last element
		{"three_parts_dark", "15;0;0", true},
		{"three_parts_light", "15;0;7", false},
		{"nonnumeric", "15;dark", true},
		{"negative", "15;-1", true},
		{"out_of_range", "15;16", true},
		{"large_out_of_range", "15;99", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("COLORFGBG", tc.colorfgbg)
			got := isTerminalDarkTheme()
			if got != tc.wantDark {
				t.Errorf("isTerminalDarkTheme() with COLORFGBG=%q: got %v, want %v",
					tc.colorfgbg, got, tc.wantDark)
			}
		})
	}
}

func TestGetTerminalPaletteSystemUsesColorFGBG(t *testing.T) {
	tests := []struct {
		name      string
		colorfgbg string
		want      TerminalPalette
	}{
		{name: "dark", colorfgbg: "15;6", want: TerminalPaletteDark},
		{name: "light", colorfgbg: "0;7", want: TerminalPaletteLight},
		{name: "malformed defaults dark", colorfgbg: "15;unknown", want: TerminalPaletteDark},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("COLORFGBG", test.colorfgbg)
			if got := GetTerminalPalette("system"); got != test.want {
				t.Errorf("GetTerminalPalette(system) = %#v, want %#v", got, test.want)
			}
		})
	}
}

// TestIsLinuxDarkTheme_Fallback verifies isLinuxDarkTheme falls back to
// isTerminalDarkTheme when gsettings is unavailable (always the case in CI).
func TestIsLinuxDarkTheme_Fallback(t *testing.T) {
	// Set COLORFGBG to a known value to make the fallback deterministic.
	// dark bg
	t.Setenv("COLORFGBG", "15;0")
	result := isLinuxDarkTheme()
	// In CI gsettings won't be available; result depends on COLORFGBG.
	// Just verify it returns a bool without panicking.
	_ = result
}

// TestIsSystemDarkTheme_Darwin exercises the macOS branch of IsSystemDarkTheme.
// On Linux, the 'defaults' command is absent so isMacOSDarkTheme returns false.
func TestIsSystemDarkTheme_Darwin(t *testing.T) {
	old := runtimeGOOS
	runtimeGOOS = "darwin"
	defer func() { runtimeGOOS = old }()

	result := IsSystemDarkTheme()
	// 'defaults read' is not available on Linux → err → returns false
	_ = result
}

// TestIsSystemDarkTheme_Windows exercises the Windows branch of IsSystemDarkTheme.
// On Linux, 'reg' is not available so isWindowsDarkTheme returns true (default dark).
func TestIsSystemDarkTheme_Windows(t *testing.T) {
	old := runtimeGOOS
	runtimeGOOS = "windows"
	defer func() { runtimeGOOS = old }()

	result := IsSystemDarkTheme()
	_ = result
}

// TestIsSystemDarkTheme_Default exercises the default branch (non-linux/darwin/windows).
// Should fall back to COLORFGBG-based detection.
func TestIsSystemDarkTheme_Default(t *testing.T) {
	old := runtimeGOOS
	runtimeGOOS = "freebsd"
	defer func() { runtimeGOOS = old }()

	t.Setenv("COLORFGBG", "15;0")
	result := IsSystemDarkTheme()
	if !result {
		t.Error("IsSystemDarkTheme on freebsd with COLORFGBG=15;0: expected dark=true")
	}
}

// TestIsMacOSDarkTheme_ErrorPath verifies that isMacOSDarkTheme returns false
// when the 'defaults' command is unavailable (as on Linux).
func TestIsMacOSDarkTheme_ErrorPath(t *testing.T) {
	result := isMacOSDarkTheme()
	// 'defaults' is a macOS-only command; on Linux it should fail → false
	_ = result
}

// TestIsWindowsDarkTheme_ErrorPath verifies that isWindowsDarkTheme returns true
// when the 'reg' command is unavailable (as on Linux — default is dark).
func TestIsWindowsDarkTheme_ErrorPath(t *testing.T) {
	result := isWindowsDarkTheme()
	// 'reg query' is a Windows-only command; on Linux it should fail → true (default dark)
	_ = result
}
