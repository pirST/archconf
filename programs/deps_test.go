package programs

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

func TestFindSatisfier(t *testing.T) {
	pkgs := []repoPkg{
		{Name: "foo", Version: "1.0-1"},
		{Name: "virt-provider", Version: "2.0-1", Provides: []string{"virt=2"}},
	}
	if got := findSatisfier(pkgs, "foo>=1"); got == nil || got.Name != "foo" {
		t.Fatalf("findSatisfier(foo>=1) = %+v, want foo", got)
	}
	if got := findSatisfier(pkgs, "virt>=2"); got == nil || got.Name != "virt-provider" {
		t.Fatalf("findSatisfier(virt>=2) = %+v, want virt-provider", got)
	}
	if got := findSatisfier(pkgs, "foo>=2"); got != nil {
		t.Fatalf("findSatisfier(foo>=2) = %+v, want nil", got)
	}
}

func TestValidPackageName(t *testing.T) {
	valid := []string{"spotify", "visual-studio-code-bin", "lib32-glibc", "foo@bar", "pkg_name", "pkg+git", "pipes.sh"}
	for _, name := range valid {
		if !validPackageName(name) {
			t.Errorf("validPackageName(%q) = false, want true", name)
		}
	}
	invalid := []string{"", ".", "..", "-foo", "--", "../etc", "foo/bar", "foo bar", "foo;rm", "foo\nbar"}
	for _, name := range invalid {
		if validPackageName(name) {
			t.Errorf("validPackageName(%q) = true, want false", name)
		}
	}
}
