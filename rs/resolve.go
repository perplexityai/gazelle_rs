package rs

import (
	"sort"

	"github.com/bazelbuild/bazel-gazelle/config"
	"github.com/bazelbuild/bazel-gazelle/label"
	"github.com/bazelbuild/bazel-gazelle/repo"
	"github.com/bazelbuild/bazel-gazelle/resolve"
	"github.com/bazelbuild/bazel-gazelle/rule"
	"github.com/bazelbuild/buildtools/build"
)

func (*rustLang) Imports(c *config.Config, r *rule.Rule, f *rule.File) []resolve.ImportSpec {
	kind := baseKind(c, r.Kind())
	if kind != "rust_library" && kind != "rust_proc_macro" {
		return nil
	}
	name := r.AttrString("crate_name")
	if name == "" {
		name = crateName(r.Name())
	}
	specs := []resolve.ImportSpec{{Lang: languageName, Imp: name}}
	if kind == "rust_proc_macro" {
		specs = append(specs,
			resolve.ImportSpec{Lang: languageName, Imp: "proc-macro:" + name},
			resolve.ImportSpec{Lang: languageName, Imp: "proc-macro-label:" + label.New("", f.Pkg, r.Name()).String()},
		)
	}
	return specs
}
func (*rustLang) Resolve(c *config.Config, ix *resolve.RuleIndex, _ *repo.RemoteCache, r *rule.Rule, raw interface{}, from label.Label) {
	data, ok := raw.(importData)
	if !ok || data.preserve {
		return
	}
	deps, macros := map[string]bool{}, map[string]bool{}
	unresolved := false
	cargo := getConfig(c).cargo
	aliases, editableAliases := crateAliases(r)
	aliasesChanged := false
	importNames := make(map[string]string)
	for _, name := range data.names {
		spec := resolve.ImportSpec{Lang: languageName, Imp: name}
		dep, overridden := resolve.FindRuleWithOverride(c, spec, languageName)
		isMacro := false
		externalName := ""
		if !overridden && len(aliases) > 0 {
			var matched []aliasMatch
			for value, imported := range aliases {
				if imported != name {
					continue
				}
				parsed, err := label.Parse(value)
				if err != nil {
					continue
				}
				abs := parsed.Abs(from.Repo, from.Pkg)
				if cargo != nil {
					if candidate, ok := cargo.byLabel[abs.String()]; ok {
						matched = appendAliasMatch(matched, aliasMatch{
							label:        candidate.label,
							macro:        candidate.macro,
							externalName: candidate.name,
						})
						continue
					}
				}
				if abs.Repo == from.Repo {
					matched = appendAliasMatch(matched, aliasMatch{label: abs})
				}
			}
			if len(matched) > 1 {
				unresolved = true
				diagnostic(c, "gazelle_rs: %s: ambiguous alias for crate %q", from.String(), name)
				continue
			}
			if len(matched) == 1 {
				dep, isMacro, externalName = matched[0].label, matched[0].macro, matched[0].externalName
				overridden = true
			}
		}
		if !overridden {
			hits := ix.FindRulesByImportWithConfig(c, spec, languageName)
			if len(hits) == 0 {
				candidates := cargo.candidates(from.Pkg, name)
				if len(candidates) > 1 {
					var selected []externalCrate
					for _, value := range append(attrDepStrings(r, "deps"), attrDepStrings(r, "proc_macro_deps")...) {
						parsed, err := label.Parse(value)
						if err != nil {
							continue
						}
						known, ok := cargo.byLabel[parsed.Abs(from.Repo, from.Pkg).String()]
						if !ok {
							continue
						}
						for _, candidate := range candidates {
							if known == candidate {
								selected = appendCrate(selected, candidate)
							}
						}
					}
					if len(selected) == 1 {
						candidates = selected
					}
				}
				if len(candidates) != 1 {
					unresolved = true
					reason := "unresolved"
					if len(candidates) > 1 {
						reason = "ambiguous external"
					}
					diagnostic(c, "gazelle_rs: %s: %s crate %q; add # gazelle:resolve rs %s <label>", from.String(), reason, name, name)
					continue
				}
				dep, isMacro, externalName = candidates[0].label, candidates[0].macro, candidates[0].name
			}
			if len(hits) > 1 {
				selected := -1
				existing := append(attrDepStrings(r, "deps"), attrDepStrings(r, "proc_macro_deps")...)
				if crate := r.AttrString("crate"); crate != "" {
					existing = append(existing, crate)
				}
				for i, hit := range hits {
					for _, value := range existing {
						old, err := label.Parse(value)
						if err == nil && old.Abs(from.Repo, from.Pkg).Equal(hit.Label) {
							if selected >= 0 && selected != i {
								selected = -2
								break
							}
							selected = i
							break
						}
					}
					if selected == -2 {
						break
					}
				}
				if selected >= 0 {
					hits = hits[selected : selected+1]
				}
			}
			if len(hits) > 1 {
				unresolved = true
				diagnostic(c, "gazelle_rs: %s: ambiguous crate %q; add # gazelle:resolve rs %s <label>", from.String(), name, name)
				continue
			}
			if len(hits) == 1 {
				dep = hits[0].Label
			}
		}
		if dep.Equal(from) {
			continue
		}
		value := dep.Rel(from.Repo, from.Pkg).String()
		if cargo != nil {
			if external, ok := cargo.byLabel[dep.String()]; ok {
				isMacro, externalName = external.macro, external.name
				// An explicit mapping supplies the import name when the lockfile
				// only guessed it from the package name.
				if overridden && external.inferred {
					externalName = ""
				}
			}
		}
		if externalName != "" {
			if previous, ok := importNames[value]; ok && previous != name {
				unresolved = true
				diagnostic(c, "gazelle_rs: %s: crate %s imported as both %s and %s; preserve explicit aliases", from.String(), value, previous, name)
				continue
			}
			importNames[value] = name
			if aliases[value] != "" && aliases[value] != name {
				unresolved = true
				diagnostic(c, "gazelle_rs: %s: alias for %s conflicts with import %s; preserve explicit aliases", from.String(), value, name)
				continue
			}
			if externalName != name {
				if !editableAliases {
					unresolved = true
					diagnostic(c, "gazelle_rs: %s: cannot add alias %s for %s; preserve explicit aliases", from.String(), name, value)
					continue
				}
				aliases[value] = name
				aliasesChanged = true
			}
		}
		for _, hit := range ix.FindRulesByImportWithConfig(c, resolve.ImportSpec{Lang: languageName, Imp: "proc-macro:" + name}, languageName) {
			if hit.Label.Equal(dep) {
				isMacro = true
			}
		}
		if !isMacro && dep.Repo == from.Repo {
			for _, hit := range ix.FindRulesByImportWithConfig(c, resolve.ImportSpec{Lang: languageName, Imp: "proc-macro-label:" + label.New("", dep.Pkg, dep.Name).String()}, languageName) {
				if hit.Label.Equal(dep) {
					isMacro = true
				}
			}
		}
		if isMacro || getConfig(c).procMacros[name] {
			macros[value] = true
		} else {
			deps[value] = true
		}
	}
	// Keep existing dependency expressions intact if extraction cannot resolve every import.
	if unresolved {
		return
	}
	if aliasesChanged {
		r.SetAttr("aliases", aliasValue{rule.ExprFromValue(aliases)})
	}
	parsedDeps := map[string]parsedDeps{
		"deps":            parseDepsExpr(r.Attr("deps")),
		"proc_macro_deps": parseDepsExpr(r.Attr("proc_macro_deps")),
	}
	inSelect := map[string]bool{}
	for _, parsed := range parsedDeps {
		if !parsed.ok {
			continue
		}
		for _, sel := range parsed.selects {
			dict := sel.List[0].(*build.DictExpr)
			for _, kv := range dict.List {
				for _, el := range kv.Value.(*build.ListExpr).List {
					inSelect[normalizeDepLabel(el.(*build.StringExpr).Value, from)] = true
				}
			}
		}
	}
	for _, entry := range []struct {
		attr   string
		values map[string]bool
	}{
		{attr: "deps", values: deps},
		{attr: "proc_macro_deps", values: macros},
	} {
		parsed := parsedDeps[entry.attr]
		if !parsed.ok {
			continue
		}
		var list []string
		for value := range entry.values {
			if inSelect[normalizeDepLabel(value, from)] {
				continue
			}
			list = append(list, value)
		}
		sort.Strings(list)
		if len(parsed.selects) == 0 {
			if len(list) > 0 {
				r.SetAttr(entry.attr, list)
			} else {
				r.DelAttr(entry.attr)
			}
			continue
		}
		r.SetAttr(entry.attr, selectDepsValue{list: list, selects: parsed.selects})
	}
}

func normalizeDepLabel(raw string, from label.Label) string {
	if parsed, err := label.Parse(raw); err == nil {
		return parsed.Abs(from.Repo, from.Pkg).String()
	}
	return raw
}

type aliasMatch struct {
	label        label.Label
	macro        bool
	externalName string
}

func appendAliasMatch(items []aliasMatch, item aliasMatch) []aliasMatch {
	for _, existing := range items {
		if existing.label.Equal(item.label) {
			return items
		}
	}
	return append(items, item)
}

func mergeStringList(generated []string, existing *build.ListExpr) *build.ListExpr {
	genSet := make(map[string]bool, len(generated))
	for _, value := range generated {
		genSet[value] = true
	}
	seen := make(map[string]bool, len(generated))
	var items []*build.StringExpr
	if existing != nil {
		for _, el := range existing.List {
			str, ok := el.(*build.StringExpr)
			if !ok {
				continue
			}
			if rule.ShouldKeep(str) || genSet[str.Value] {
				if !seen[str.Value] {
					items = append(items, str)
					seen[str.Value] = true
				}
			}
		}
	}
	for _, value := range generated {
		if !seen[value] {
			items = append(items, &build.StringExpr{Value: value})
			seen[value] = true
		}
	}
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Value < items[j].Value
	})
	exprs := make([]build.Expr, len(items))
	for i, item := range items {
		exprs[i] = item
	}
	out := &build.ListExpr{List: exprs}
	if existing != nil {
		out.Comments = existing.Comments
		out.ForceMultiLine = existing.ForceMultiLine
	}
	return out
}

func buildSelectDepsExpr(base *build.ListExpr, selects []*build.CallExpr) build.Expr {
	var expr build.Expr
	if base != nil && len(base.List) > 0 {
		expr = base
	}
	for _, sel := range selects {
		if expr == nil {
			expr = sel
		} else {
			expr = &build.BinaryExpr{X: expr, Op: "+", Y: sel}
		}
	}
	return expr
}

// selectDepsValue merges Gazelle-managed unconditional dependencies with
// user-owned literal select() calls while preserving `# keep` items and comments.
type selectDepsValue struct {
	list    []string
	selects []*build.CallExpr
}

func (v selectDepsValue) BzlExpr() build.Expr {
	var base *build.ListExpr
	if len(v.list) > 0 {
		base = rule.ExprFromValue(v.list).(*build.ListExpr)
	}
	return buildSelectDepsExpr(base, v.selects)
}

func (v selectDepsValue) Merge(other build.Expr) build.Expr {
	if other == nil {
		return v.BzlExpr()
	}
	if rule.ShouldKeep(other) {
		return other
	}
	parsed := parseDepsExpr(other)
	if !parsed.ok || len(parsed.selects) == 0 {
		return v.BzlExpr()
	}
	base := mergeStringList(v.list, parsed.base)
	return buildSelectDepsExpr(base, parsed.selects)
}

func crateAliases(r *rule.Rule) (map[string]string, bool) {
	aliases := make(map[string]string)
	if r.Attr("aliases") == nil {
		return aliases, true
	}
	dict, ok := r.Attr("aliases").(*build.DictExpr)
	if !ok {
		return aliases, false
	}
	for _, entry := range dict.List {
		key, keyOK := entry.Key.(*build.StringExpr)
		value, valueOK := entry.Value.(*build.StringExpr)
		if !keyOK || !valueOK {
			return aliases, false
		}
		aliases[key.Value] = value.Value
	}
	return aliases, true
}

// Gazelle's default dictionary merger handles select lists, not label-to-name
// dictionaries. Preserve handwritten aliases and their comments when adding keys.
type aliasValue struct{ expr build.Expr }

func (v aliasValue) BzlExpr() build.Expr { return v.expr }
func (v aliasValue) Merge(other build.Expr) build.Expr {
	if other == nil {
		return v.expr
	}
	src, srcOK := v.expr.(*build.DictExpr)
	dst, dstOK := other.(*build.DictExpr)
	if !srcOK || !dstOK {
		return other
	}
	merged := *dst
	merged.List = append([]*build.KeyValueExpr{}, dst.List...)
	keys := make(map[string]bool)
	for _, entry := range dst.List {
		key, ok := entry.Key.(*build.StringExpr)
		if !ok {
			return other
		}
		keys[key.Value] = true
	}
	for _, entry := range src.List {
		key, ok := entry.Key.(*build.StringExpr)
		if !ok {
			return other
		}
		if !keys[key.Value] {
			merged.List = append(merged.List, entry)
		}
	}
	return &merged
}
