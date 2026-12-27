package aur

import "testing"

func TestSplitDep(t *testing.T) {
	tests := []struct {
		in      string
		name    string
		mod     string
		version string
	}{
		{"foo", "foo", "", ""},
		{"foo>=1.2", "foo", ">=", "1.2"},
		{"foo<=1.2", "foo", "<=", "1.2"},
		{"foo=1.2-1", "foo", "=", "1.2-1"},
		{"foo>1", "foo", ">", "1"},
		{"foo<2", "foo", "<", "2"},
		{"libalpm.so=16-64", "libalpm.so", "=", "16-64"},
	}
	for _, tt := range tests {
		name, mod, version := splitDep(tt.in)
		if name != tt.name || mod != tt.mod || version != tt.version {
			t.Errorf("splitDep(%q) = (%q, %q, %q), want (%q, %q, %q)",
				tt.in, name, mod, version, tt.name, tt.mod, tt.version)
		}
	}
}

func TestSatisfiesPackage(t *testing.T) {
	tests := []struct {
		name     string
		dep      string
		pkgName  string
		version  string
		provides []string
		want     bool
	}{
		{"literal", "foo", "foo", "1.0-1", nil, true},
		{"literal wrong version", "foo>=2", "foo", "1.0-1", nil, false},
		{"literal version ok", "foo>=1", "foo", "1.0-1", nil, true},
		{"unversioned provide", "bar", "foo", "1.0-1", []string{"bar"}, true},
		{"unversioned provide versioned dep", "bar>=1", "foo", "1.0-1", []string{"bar"}, false},
		{"versioned provide", "bar>=1", "foo", "1.0-1", []string{"bar=2"}, true},
		{"versioned provide too old", "bar>=3", "foo", "1.0-1", []string{"bar=2"}, false},
		{"different name", "bar", "foo", "1.0-1", []string{"baz"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := satisfiesPackage(tt.dep, tt.pkgName, tt.version, tt.provides); got != tt.want {
				t.Fatalf("satisfiesPackage(%q, %q, %q, %v) = %v, want %v",
					tt.dep, tt.pkgName, tt.version, tt.provides, got, tt.want)
			}
		})
	}
}
