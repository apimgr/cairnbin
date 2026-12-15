package app

import "testing"

func TestEffectiveBuildVersion(t *testing.T) {
	tests := []struct {
		name     string
		version  string
		commitID string
		want     string
	}{
		{name: "devel uses commit identity", version: "devel", commitID: "a1b2c3d", want: "a1b2c3d"},
		{name: "long commit is shortened", version: "devel", commitID: "A1B2C3D4E5F6", want: "a1b2c3d"},
		{name: "unidentified local devel", version: "devel", commitID: "N/A", want: "devel"},
		{name: "release remains unchanged", version: "1.2.3", commitID: "a1b2c3d", want: "1.2.3"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := effectiveBuildVersion(test.version, test.commitID); got != test.want {
				t.Fatalf("effectiveBuildVersion(%q, %q) = %q, want %q", test.version, test.commitID, got, test.want)
			}
		})
	}
}
