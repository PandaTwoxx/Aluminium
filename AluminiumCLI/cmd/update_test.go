package cmd

import "testing"

func TestIsHomebrewManaged(t *testing.T) {
	tests := []struct {
		name       string
		executable string
		want       bool
	}{
		{
			name:       "Homebrew Cellar",
			executable: "/opt/homebrew/Cellar/aluminium/1.0.0/bin/aluminium",
			want:       true,
		},
		{
			name:       "Homebrew prefix",
			executable: "/opt/homebrew/bin/aluminium",
			want:       true,
		},
		{
			name:       "installer-managed binary",
			executable: "/Users/example/.aluminium/bin/aluminium",
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isHomebrewManaged(tt.executable); got != tt.want {
				t.Errorf("isHomebrewManaged(%q) = %t, want %t", tt.executable, got, tt.want)
			}
		})
	}
}
