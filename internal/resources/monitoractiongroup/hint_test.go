package monitoractiongroup

import "testing"

func TestHintMatches(t *testing.T) {
	cases := []struct {
		hint, url string
		want      bool
	}{
		{"https://hooks.exemple.fr/…", "https://hooks.exemple.fr/ccp/abc", true},
		{"https://hooks.exemple.fr/...", "https://hooks.exemple.fr/ccp", true},
		{"https://HOOKS.exemple.fr/…", "https://hooks.exemple.fr/x", true},
		{"https://hooks.exemple.fr/…", "https://hooks.exemple.fr:443/x", true},
		{"https://hooks.exemple.fr/…", "https://hooks.exemple.fr", true},
		{"https://hooks.exemple.fr:8443/…", "https://hooks.exemple.fr/x", false},
		{"https://hooks.exemple.fr/…", "https://autre.exemple.fr/x", false},
		{"https://hooks.slack.com/services/T0/…", "https://hooks.slack.com/services/T0/B1/z", true},
		{"https://hooks.slack.com/services/T0/…", "https://hooks.slack.com/services/T9/B1/z", false},
		{"", "https://n-importe.où/", true},
	}
	for _, c := range cases {
		if got := HintMatches(c.hint, c.url); got != c.want {
			t.Errorf("HintMatches(%q, %q) = %v, attendu %v", c.hint, c.url, got, c.want)
		}
	}
}
