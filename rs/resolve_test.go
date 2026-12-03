package rs

import (
	"reflect"
	"testing"

	"github.com/bazelbuild/bazel-gazelle/config"
	"github.com/bazelbuild/bazel-gazelle/label"
	"github.com/bazelbuild/bazel-gazelle/resolve"
	"github.com/bazelbuild/bazel-gazelle/rule"
)

func TestFirstPartyAliases(t *testing.T) {
	newIndex := func(t *testing.T, l *rustLang, c *config.Config) *resolve.RuleIndex {
		t.Helper()
		ix := resolve.NewRuleIndex(func(*rule.Rule, string) resolve.Resolver { return l })
		for _, pkg := range []struct {
			name string
			src  string
		}{
			{
				name: "lib/cap",
				src: `
rust_library(name = "cap", crate_name = "runtime_cap")
rust_library(name = "cap_alt", crate_name = "alt_runtime")
`,
			},
			{
				name: "lib/macros",
				src: `
rust_proc_macro(name = "my_macros", crate_name = "orig_macros")
`,
			},
		} {
			f, err := rule.LoadData("BUILD.bazel", pkg.name, []byte(pkg.src))
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range f.Rules {
				ix.AddRule(c, r, f)
			}
		}
		ix.Finish()
		return ix
	}

	for _, tc := range []struct {
		name       string
		source     string
		directives []rule.Directive
		imported   string
		wantDeps   []string
		wantMacros []string
	}{
		{
			name:     "base_target_resolves_normally",
			source:   `rust_library(name = "app")`,
			imported: "runtime_cap",
			wantDeps: []string{"//lib/cap"},
		},
		{
			name:     "first_party_alt_alias",
			source:   `rust_library(name = "app_alt", aliases = {"//lib/cap:cap_alt": "runtime_cap"})`,
			imported: "runtime_cap",
			wantDeps: []string{"//lib/cap:cap_alt"},
		},
		{
			name:     "relative_first_party_alias",
			source:   `rust_library(name = "app_alt", aliases = {":local_alt": "local_lib"})`,
			imported: "local_lib",
			wantDeps: []string{":local_alt"},
		},
		{
			name:       "aliased_first_party_proc_macro",
			source:     `rust_library(name = "app", aliases = {"//lib/macros:my_macros": "renamed_macros"})`,
			imported:   "renamed_macros",
			wantMacros: []string{"//lib/macros:my_macros"},
		},
		{
			name:     "duplicate_spelling_deduplicates",
			source:   `rust_library(name = "app", aliases = {":local_alt": "local_lib", "//app:local_alt": "local_lib"})`,
			imported: "local_lib",
			wantDeps: []string{":local_alt"},
		},
		{
			name:     "ambiguous_first_party_aliases_preserve_deps",
			source:   `rust_library(name = "app", aliases = {"//lib/cap:cap_alt": "runtime_cap", "//lib/other:cap_alt": "runtime_cap"}, deps = ["//existing:keep"])`,
			imported: "runtime_cap",
			wantDeps: []string{"//existing:keep"},
		},
		{
			name:       "unclassified_external_alias_ignored",
			source:     `rust_library(name = "app", aliases = {"@ext//:derive": "renamed_derive"}, proc_macro_deps = ["@ext//:derive"])`,
			imported:   "renamed_derive",
			wantMacros: []string{"@ext//:derive"},
		},
		{
			name:       "resolve_directive_takes_precedence_over_alias",
			source:     `rust_library(name = "app", aliases = {"//lib/cap:cap_alt": "runtime_cap"})`,
			directives: []rule.Directive{{Key: "resolve", Value: "rs runtime_cap //override:cap"}},
			imported:   "runtime_cap",
			wantDeps:   []string{"//override:cap"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := config.New()
			l := NewLanguage().(*rustLang)
			l.Configure(c, "", rule.EmptyFile("BUILD.bazel", ""))
			rc := &resolve.Configurer{}
			rc.RegisterFlags(nil, "", c)
			dirFile := rule.EmptyFile("BUILD.bazel", "app")
			dirFile.Directives = tc.directives
			rc.Configure(c, "app", dirFile)
			ix := newIndex(t, l, c)
			parsed, err := rule.LoadData("BUILD.bazel", "app", []byte(tc.source))
			if err != nil {
				t.Fatal(err)
			}
			r := parsed.Rules[0]
			l.Resolve(c, ix, nil, r, importData{names: []string{tc.imported}}, label.New("", "app", r.Name()))
			if !reflect.DeepEqual(attrDepStrings(r, "deps"), tc.wantDeps) || !reflect.DeepEqual(attrDepStrings(r, "proc_macro_deps"), tc.wantMacros) {
				t.Fatalf("got deps=%v macros=%v, want deps=%v macros=%v", attrDepStrings(r, "deps"), attrDepStrings(r, "proc_macro_deps"), tc.wantDeps, tc.wantMacros)
			}
		})
	}
}
