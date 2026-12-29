package frontend

import (
	"fmt"
	"go/types"
	"strconv"
	"strings"

	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/mode"
	"github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/source"
	compilerTag "github.com/WindowsSov8forUs/sonolus-go/v2/internal/compiler/tag"
)

type tagValue = compilerTag.Value

func sonolusTag(tag string) (tagValue, bool) {
	return compilerTag.Parse(tag, "sonolus")
}

func archetypeTagProblem(raw string) string {
	if !strings.Contains(raw, "archetype") {
		return ""
	}
	found := false
	for raw != "" {
		raw = strings.TrimLeft(raw, " ")
		if raw == "" {
			break
		}
		key, rest, ok := strings.Cut(raw, ":")
		quoted, err := strconv.QuotedPrefix(rest)
		if !ok || err != nil || quoted[0] != '"' || strings.ContainsAny(key, " \t\n\"") {
			if strings.Contains(raw, "archetype") {
				return "malformed archetype tag"
			}
			break
		}
		raw = rest[len(quoted):]
		if key != "archetype" {
			continue
		}
		if found {
			return "duplicate archetype tag"
		}
		found = true
		value, _ := strconv.Unquote(quoted)
		seen := map[string]bool{}
		for _, item := range strings.Split(value, ",") {
			k, _, _ := strings.Cut(item, "=")
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			if seen[k] {
				return "duplicate archetype parameter " + k
			}
			seen[k] = true
		}
	}
	return ""
}

func archetypeTag(tag string) (tagValue, bool) {
	return compilerTag.Parse(tag, "archetype")
}

func configurationTag(tag string) (tagValue, bool) {
	return compilerTag.Parse(tag, "configuration")
}

func validateTag(where string, tag tagValue, flags, items []string) []error {
	var errs []error
	for _, key := range tag.Unknown(flags, items) {
		errs = append(errs, fmt.Errorf("%s: unknown %s tag %q", where, tag.Name, key))
	}
	return errs
}

func namedType(t types.Type) (*types.Named, bool) {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		t = p.Elem()
	}
	n, ok := types.Unalias(t).(*types.Named)
	return n, ok
}

func typeID(t types.Type) string {
	n, ok := namedType(t)
	if !ok || n.Obj().Pkg() == nil {
		return ""
	}
	return n.Obj().Pkg().Path() + "." + n.Obj().Name()
}

func markerID(m mode.Mode, name string) string {
	return source.SonolusPkgPath() + "/" + string(m) + "." + name
}

func rootID(name string) string { return source.SonolusPkgPath() + "." + name }

var resourceMarkerKinds = map[string]string{
	rootID("SkinResource"):            "Skin",
	rootID("EffectResource"):          "Effect",
	rootID("ParticleResource"):        "Particle",
	rootID("BucketsResource"):         "Buckets",
	rootID("InstructionResource"):     "Instruction",
	rootID("InstructionIconResource"): "InstructionIcon",
}

type markerField struct {
	id    string
	tag   tagValue
	field *types.Var
}

func structMarkers(named *types.Named) []markerField {
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return nil
	}
	var result []markerField
	for i := 0; i < st.NumFields(); i++ {
		field := st.Field(i)
		if !field.Embedded() {
			continue
		}
		id := typeID(field.Type())
		if id == "" {
			continue
		}
		tag, _ := archetypeTag(st.Tag(i))
		result = append(result, markerField{id: id, tag: tag, field: field})
	}
	return result
}

func promotedLevelGlobalMarker(named *types.Named, seen map[*types.Named]bool) string {
	if named == nil || seen[named] {
		return ""
	}
	seen[named] = true
	st, ok := named.Underlying().(*types.Struct)
	if !ok {
		return ""
	}
	for index := 0; index < st.NumFields(); index++ {
		field := st.Field(index)
		if !field.Embedded() {
			continue
		}
		id := typeID(field.Type())
		if id == rootID("LevelMemoryResource") || id == rootID("LevelDataResource") {
			return id
		}
		embedded, ok := namedType(field.Type())
		if ok {
			if id := promotedLevelGlobalMarker(embedded, seen); id != "" {
				return id
			}
		}
	}
	return ""
}

func primaryDeclarationMarker(named *types.Named) (markerField, bool, []error) {
	var primary []markerField
	var errs []error
	for _, candidate := range structMarkers(named) {
		isPrimary := candidate.id == rootID("Configuration") || candidate.id == rootID("StreamResource") ||
			candidate.id == rootID("LevelMemoryResource") || candidate.id == rootID("LevelDataResource")
		if _, ok := resourceMarkerKinds[candidate.id]; ok {
			isPrimary = true
		}
		isCallbackOrders := false
		for _, candidateMode := range orderedModes {
			if candidate.id == markerID(candidateMode, "Archetype") || candidate.id == markerID(candidateMode, "GlobalCallbacks") {
				isPrimary = true
			}
			if candidate.id == markerID(candidateMode, "CallbackOrders") {
				isCallbackOrders = true
			}
		}
		if isPrimary {
			primary = append(primary, candidate)
			continue
		}
		separator := strings.LastIndex(candidate.id, ".")
		candidatePackage := ""
		if separator >= 0 {
			candidatePackage = candidate.id[:separator]
		}
		if source.IsSonolusPkgPath(candidatePackage) && (len(candidate.tag.Flags) != 0 || len(candidate.tag.Items) != 0) && !isCallbackOrders {
			errs = append(errs, fmt.Errorf("%s.%s: unknown Sonolus declaration marker %s", named.Obj().Name(), candidate.field.Name(), candidate.id))
		}
	}
	if len(primary) > 1 {
		errs = append(errs, fmt.Errorf("%s: multiple declaration markers are not allowed", named.Obj().Name()))
		return markerField{}, false, errs
	}
	if len(primary) == 0 {
		if id := promotedLevelGlobalMarker(named, map[*types.Named]bool{}); id != "" {
			errs = append(errs, fmt.Errorf("%s: %s must be embedded directly; promoted level global markers are not allowed", named.Obj().Name(), id))
		}
		return markerField{}, false, errs
	}
	isArchetype := false
	for _, candidateMode := range orderedModes {
		if primary[0].id == markerID(candidateMode, "Archetype") {
			isArchetype = true
			break
		}
	}
	if !isArchetype {
		st := named.Underlying().(*types.Struct)
		for i := 0; i < st.NumFields(); i++ {
			if _, ok := archetypeTag(st.Tag(i)); ok {
				errs = append(errs, fmt.Errorf("%s.%s: archetype struct tags are only valid on archetype declarations", named.Obj().Name(), st.Field(i).Name()))
			}
		}
	}
	return primary[0], true, errs
}
