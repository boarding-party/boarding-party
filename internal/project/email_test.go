package project

import "testing"

func TestSignupEmail(t *testing.T) {
	tests := []struct {
		name, base, seed, want string
	}{
		{"plain base", "info@ex.test", "ab12", "info+ab12@ex.test"},
		{"plus base extends tag", "info+megan@ex.test", "ab12", "info+megan-ab12@ex.test"},
		{"seed sanitised", "info@ex.test", "Run-42!", "info+run42@ex.test"},
		{"keeps local case", "Info+Megan@ex.test", "ab12", "Info+Megan-ab12@ex.test"},
		{"empty base", "", "ab12", ""},
		{"empty seed", "info@ex.test", "", ""},
		{"seed all junk", "info@ex.test", "!!!", ""},
		{"not an email", "notanemail", "ab12", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := SignupEmail(tc.base, tc.seed); got != tc.want {
				t.Errorf("SignupEmail(%q, %q) = %q, want %q", tc.base, tc.seed, got, tc.want)
			}
		})
	}
}

func TestAddressMatches(t *testing.T) {
	tests := []struct {
		name, persona, incoming string
		want                    bool
	}{
		{"exact", "cast+john@ex.test", "cast+john@ex.test", true},
		{"case insensitive", "Cast+John@ex.test", "cast+john@ex.test", true},
		{"plain base variant", "info@ex.test", "info+9fe2@ex.test", true},
		{"plus base variant", "info+megan@ex.test", "info+megan-9fe2@ex.test", true},
		{"tag boundary guards prefix", "info+meg@ex.test", "info+megan-9fe2@ex.test", false},
		{"different mailbox", "info@ex.test", "other+x@ex.test", false},
		{"different domain", "info@ex.test", "info+x@other.test", false},
		{"plain base needs plus not dash", "info@ex.test", "info-x@ex.test", false},
		{"unrelated", "cast+john@ex.test", "cast+ada@ex.test", false},
		{"digit replay variant", "info+megan@ex.test", "info+megan-123456@ex.test", true},
		{"variant dash in remainder rejected", "info@ex.test", "info+a-b@ex.test", false},
		{"variant dot in remainder rejected", "info@ex.test", "info+a.b@ex.test", false},
		{"variant empty remainder rejected", "info@ex.test", "info+@ex.test", false},
		{"variant over 20 chars rejected", "info@ex.test", "info+abcdefghijklmnopqrstu@ex.test", false},
		{"variant 20 chars ok", "info@ex.test", "info+abcdefghijklmnopqrst@ex.test", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := AddressMatches(tc.persona, tc.incoming); got != tc.want {
				t.Errorf("AddressMatches(%q, %q) = %v, want %v", tc.persona, tc.incoming, got, tc.want)
			}
		})
	}
}

func TestVariantKin(t *testing.T) {
	tests := []struct {
		name, a, b string
		want       bool
	}{
		{"tag and its run variant", "info+meg@ex.test", "info+meg-7@ex.test", true},
		{"run variant then tag", "info+meg-7@ex.test", "info+meg@ex.test", true},
		{"distinct siblings", "info+meg@ex.test", "info+megan@ex.test", false},
		{"plain base and tagged child is intended", "info@ex.test", "info+megan@ex.test", false},
		{"both plain", "info@ex.test", "info@ex.test", false},
		{"different domain", "info+meg@ex.test", "info+meg-7@other.test", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := VariantKin(tc.a, tc.b); got != tc.want {
				t.Errorf("VariantKin(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

// A SignupEmail variant always routes back to the persona it was built from.
func TestSignupEmailRoundTrips(t *testing.T) {
	for _, base := range []string{"info@ex.test", "info+megan@ex.test", "Cast+John@ex.test"} {
		v := SignupEmail(base, "run9fe2")
		if v == "" {
			t.Fatalf("SignupEmail(%q) empty", base)
		}
		if !AddressMatches(base, v) {
			t.Errorf("AddressMatches(%q, %q) = false, want true", base, v)
		}
	}
}
