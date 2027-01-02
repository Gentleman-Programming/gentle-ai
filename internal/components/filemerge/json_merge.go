package filemerge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// jsonBOM is the UTF-8 byte order mark some editors write before a JSON
// document. It is encoding metadata, not content: parsers ignore it and
// writers keep it when the user's file already had one.
var jsonBOM = []byte("\xEF\xBB\xBF")

// splitJSONBOM separates a leading UTF-8 BOM from the document body.
func splitJSONBOM(raw []byte) (bom, body []byte) {
	if bytes.HasPrefix(raw, jsonBOM) {
		return jsonBOM, raw[len(jsonBOM):]
	}
	return nil, raw
}

// withJSONBOMOf prefixes out with the BOM of base, when base has one.
func withJSONBOMOf(base, out []byte) []byte {
	if bom, _ := splitJSONBOM(base); bom != nil {
		return append(append([]byte{}, bom...), out...)
	}
	return out
}

// MergeJSONObjects merges overlayJSON into baseJSON. A blank base is an empty
// object; any other base that does not parse is refused, never replaced, because
// it may still hold every setting the user has.
func MergeJSONObjects(baseJSON []byte, overlayJSON []byte) ([]byte, error) {
	merged, err := mergeJSONObjects(baseJSON, overlayJSON)
	if err != nil {
		return nil, err
	}
	return withJSONBOMOf(baseJSON, merged), nil
}

func mergeJSONObjects(baseJSON []byte, overlayJSON []byte) ([]byte, error) {
	_, baseJSON = splitJSONBOM(baseJSON)
	base, err := unmarshalJSONObject(baseJSON)
	if err != nil {
		return nil, fmt.Errorf("refuse to overwrite a file that is not valid JSON (comments and trailing commas are accepted, other JSON5 syntax is not); fix its syntax or move the file away, then retry: %w", err)
	}

	overlay, err := unmarshalJSONObject(overlayJSON)
	if err != nil {
		return nil, fmt.Errorf("unmarshal overlay json: %w", err)
	}

	merged := mergeObjects(base, overlay)
	encoded, err := MarshalJSONPreservingPermissions(baseJSON, merged)
	if err != nil {
		return nil, fmt.Errorf("marshal merged json: %w", err)
	}

	return append(encoded, '\n'), nil
}

// MergeJSONObjectsForPath selects the JSON object merge mode appropriate for
// path. JSONC files preserve comments and formatting around untouched values;
// strict JSON files are normalized through standard JSON encoding.
//
// OpenCode and Kilocode resolve .jsonc settings paths, so the JSONC branch is the
// OpenCode merge (see MergeOpenCodeJSONCObjects); every .json path keeps the
// shared merge behavior for all agents.
func MergeJSONObjectsForPath(path string, baseJSON []byte, overlayJSON []byte) ([]byte, error) {
	merge := MergeJSONObjects
	if strings.HasSuffix(path, ".jsonc") {
		merge = MergeOpenCodeJSONCObjects
	}
	merged, err := merge(baseJSON, overlayJSON)
	if err != nil {
		return nil, fmt.Errorf("merge %q: %w", path, err)
	}
	return merged, nil
}

// MergeOpenCodeJSONCObjects merges JSON object overlays into OpenCode settings
// while preserving the surrounding JSONC document text. It rewrites only
// top-level values touched by the overlay, keeping unrelated comments and
// trailing commas intact. It refuses duplicate keys at any depth, escaped
// spellings of touched keys and comments inside touched values, all of which
// the map-based rewrite would silently collapse or discard.
func MergeOpenCodeJSONCObjects(baseJSON []byte, overlayJSON []byte) ([]byte, error) {
	_, body := splitJSONBOM(baseJSON)
	merged, err := mergeOpenCodeJSONCObjects(body, overlayJSON)
	if err != nil {
		if merged != nil {
			// Refusals return the unchanged base document.
			merged = baseJSON
		}
		return merged, err
	}
	return withJSONBOMOf(baseJSON, merged), nil
}

func mergeOpenCodeJSONCObjects(baseJSON []byte, overlayJSON []byte) ([]byte, error) {
	if len(bytes.TrimSpace(baseJSON)) == 0 {
		// Route empty bases through the same JSONC upsert path as "{}", so a
		// fresh .jsonc file does not reformat on its second write.
		baseJSON = []byte("{}")
	}
	if err := RejectDuplicateJSONKeys(baseJSON); err != nil {
		return baseJSON, fmt.Errorf("refuse to merge JSONC settings; resolve duplicate keys and retry: %w", err)
	}
	base, err := unmarshalJSONObject(baseJSON)
	if err != nil {
		return baseJSON, fmt.Errorf("refuse to merge malformed jsonc: %w", err)
	}
	overlay, err := unmarshalJSONObject(overlayJSON)
	if err != nil {
		return nil, fmt.Errorf("unmarshal overlay json: %w", err)
	}
	for key := range overlay {
		if escapedTopLevelJSONCKey(string(baseJSON), base, key) {
			return baseJSON, fmt.Errorf("refuse to rewrite JSONC %q with an escaped key spelling; use its unescaped spelling and retry", key)
		}
		if topLevelJSONCKeyCount(string(baseJSON), key) > 1 {
			return baseJSON, fmt.Errorf("refuse to merge jsonc with duplicate touched top-level key %q", key)
		}
		if JSONCTopLevelValueHasComments(baseJSON, key) {
			return baseJSON, fmt.Errorf("refuse to rewrite JSONC %q with nested comments; move comments outside this value before retrying", key)
		}
	}

	merged := mergeObjects(base, overlay)
	encoded, err := MarshalJSONPreservingPermissions(baseJSON, merged)
	if err != nil {
		return nil, err
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &members); err != nil {
		return nil, err
	}
	updated := string(baseJSON)
	for key := range overlay {
		updated = upsertTopLevelJSONCValue(updated, key, string(members[key]))
	}
	if !strings.HasSuffix(updated, "\n") {
		updated += "\n"
	}
	return []byte(updated), nil
}

// MarshalJSONPreservingPermissions retains existing rule order when a settings
// writer changes unrelated fields. Permission objects are order-sensitive in
// OpenCode; ordinary objects keep the existing sorted encoding convention.
func MarshalJSONPreservingPermissions(base []byte, value any) ([]byte, error) {
	return marshalPermissionOrder(normalizeJSON(base), value, false)
}

// MergeJSONDefaultsForPath fills missing values without overriding user policy.
// New rules precede existing rules, except that an existing catch-all allow
// stays in place as the fallback and new defaults follow it. Existing rule
// order and scalar values win.
func MergeJSONDefaultsForPath(path string, baseJSON, defaultsJSON []byte) ([]byte, error) {
	return mergeJSONDefaultsForPath(path, baseJSON, defaultsJSON, false)
}

// MergeOpenCodeJSONDefaultsForPath is MergeJSONDefaultsForPath for OpenCode
// settings writers. It additionally refuses duplicate keys at any depth,
// escaped spellings of touched keys and comments inside touched JSONC values.
func MergeOpenCodeJSONDefaultsForPath(path string, baseJSON, defaultsJSON []byte) ([]byte, error) {
	return mergeJSONDefaultsForPath(path, baseJSON, defaultsJSON, true)
}

func mergeJSONDefaultsForPath(path string, baseJSON, defaultsJSON []byte, openCode bool) ([]byte, error) {
	_, body := splitJSONBOM(baseJSON)
	merged, err := mergeJSONDefaultsForPathBody(path, body, defaultsJSON, openCode)
	if err != nil {
		return nil, err
	}
	return withJSONBOMOf(baseJSON, merged), nil
}

func mergeJSONDefaultsForPathBody(path string, baseJSON, defaultsJSON []byte, openCode bool) ([]byte, error) {
	if openCode {
		if err := RejectDuplicateJSONKeys(baseJSON); err != nil {
			return nil, fmt.Errorf("refuse defaults over settings; resolve duplicate keys and retry: %w", err)
		}
	}
	base, err := unmarshalJSONObject(baseJSON)
	if err != nil {
		return nil, fmt.Errorf("refuse defaults over unreadable settings: %w", err)
	}
	defaults, err := unmarshalJSONObject(defaultsJSON)
	if err != nil {
		return nil, err
	}
	encoded, err := marshalPermissionOrder(normalizeJSON(baseJSON), mergeObjectScope(defaults, base, false, false), false)
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(path, ".jsonc") || len(bytes.TrimSpace(baseJSON)) == 0 {
		return append(encoded, '\n'), nil
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &members); err != nil {
		return nil, err
	}
	updated := string(baseJSON)
	for key := range defaults {
		if openCode && escapedTopLevelJSONCKey(updated, base, key) {
			return nil, fmt.Errorf("refuse to rewrite JSONC %q with an escaped key spelling; use its unescaped spelling and retry", key)
		}
		if topLevelJSONCKeyCount(updated, key) > 1 {
			return nil, fmt.Errorf("duplicate defaults key %q", key)
		}
		if openCode && JSONCTopLevelValueHasComments([]byte(updated), key) {
			return nil, fmt.Errorf("refuse to rewrite JSONC %q with nested comments; move comments outside this value before retrying", key)
		}
		updated = upsertTopLevelJSONCValue(updated, key, string(members[key]))
	}
	return []byte(strings.TrimRight(updated, "\n") + "\n"), nil
}

func marshalPermissionOrder(base []byte, value any, ordered bool) ([]byte, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return json.Marshal(value)
	}
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(base, &raw)
	var existing, added []string
	if ordered && raw != nil {
		decoder := json.NewDecoder(bytes.NewReader(base))
		_, _ = decoder.Token()
		for decoder.More() {
			key, _ := decoder.Token()
			var ignored json.RawMessage
			if err := decoder.Decode(&ignored); err != nil {
				return nil, err
			}
			if _, present := object[key.(string)]; present {
				existing = append(existing, key.(string))
			}
		}
	}
	for key := range object {
		if !ordered || raw[key] == nil {
			added = append(added, key)
		}
	}
	sort.Strings(added)
	// Permission rules resolve last-match-wins, so an added catch-all "*" must
	// precede every added rule: keys starting with a quote or another byte below
	// '*' would otherwise sort ahead of it and be overridden by it.
	if ordered {
		for i, key := range added {
			if key == "*" {
				added = append([]string{"*"}, append(added[:i:i], added[i+1:]...)...)
				break
			}
		}
	}
	keys := append(append([]string{}, existing...), added...)
	// Newly introduced rules must not override existing custom rules.
	if ordered {
		keys = append(append([]string{}, added...), existing...)
		// An existing catch-all allow would override every added rule placed
		// before it, wherever the user put it. Insert the added rules right after
		// it and keep every user rule in place: rules before the catch-all were
		// already overridden by it, and rules after it still win.
		for i, key := range existing {
			if key == "*" && string(raw["*"]) == `"allow"` {
				keys = append(append(append([]string{}, existing[:i+1]...), added...), existing[i+1:]...)
				break
			}
		}
	}
	var compact bytes.Buffer
	compact.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			compact.WriteByte(',')
		}
		name, _ := json.Marshal(key)
		compact.Write(name)
		compact.WriteByte(':')
		child, err := marshalPermissionOrder(raw[key], object[key], ordered || key == "permission")
		if err != nil {
			return nil, err
		}
		compact.Write(child)
	}
	compact.WriteByte('}')
	var indented bytes.Buffer
	if err := json.Indent(&indented, compact.Bytes(), "", "  "); err != nil {
		return nil, err
	}
	return indented.Bytes(), nil
}

func unmarshalJSONObject(raw []byte) (map[string]any, error) {
	_, raw = splitJSONBOM(raw)
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}

	if object, err := DecodeStrictJSONObject(raw); err == nil {
		return object, nil
	}

	return DecodeStrictJSONObject(normalizeJSON(raw))
}

// UnmarshalJSONObject decodes a JSON object using the same JSONC normalization
// accepted by MergeJSONObjects: comments are stripped and trailing commas are
// removed before falling back to strict JSON decoding errors. Numbers decode
// as json.Number, as in DecodeStrictJSONObject.
func UnmarshalJSONObject(raw []byte) (map[string]any, error) {
	return unmarshalJSONObject(raw)
}

// DecodeStrictJSONObject decodes exactly one JSON document with the validation
// and error text of json.Unmarshal, but keeps numbers as json.Number so a
// rewrite re-encodes every number token exactly as the user wrote it.
func DecodeStrictJSONObject(raw []byte) (map[string]any, error) {
	var document json.RawMessage
	if err := json.Unmarshal(raw, &document); err != nil {
		return nil, err
	}
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil {
		return nil, err
	}
	return object, nil
}

// RejectDuplicateJSONKeys checks decoded JSON/JSONC object keys at every depth.
// Call before decoding user settings into a map for a rewrite.
func RejectDuplicateJSONKeys(raw []byte) error {
	return rejectDuplicateJSONKeys(raw)
}

// rejectDuplicateJSONKeys checks every object before a map decoder can collapse
// duplicate user keys. The migration must never serialize such a document.
func rejectDuplicateJSONKeys(raw []byte) error {
	_, raw = splitJSONBOM(raw)
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(normalizeJSON(raw)))
	decoder.UseNumber()
	var walk func() error
	walk = func() error {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for decoder.More() {
				keyToken, err := decoder.Token()
				if err != nil {
					return err
				}
				key := keyToken.(string)
				if seen[key] {
					return fmt.Errorf("duplicate JSON key %q", key)
				}
				seen[key] = true
				if err := walk(); err != nil {
					return err
				}
			}
		case '[':
			for decoder.More() {
				if err := walk(); err != nil {
					return err
				}
			}
		default:
			return fmt.Errorf("unexpected JSON delimiter %q", delim)
		}
		_, err = decoder.Token()
		return err
	}
	return walk()
}

// RemoveLegacyOpenCodeAgentMarkers drops only the retired SDD ownership marker
// from explicitly named agent definitions. JSONC edits remain local to the
// property, preserving unrelated comments and formatting.
func RemoveLegacyOpenCodeAgentMarkers(path string, raw []byte, names []string) ([]byte, error) {
	if err := rejectDuplicateJSONKeys(raw); err != nil {
		return raw, fmt.Errorf("refuse OpenCode settings with duplicate or malformed keys: %w", err)
	}
	root, err := unmarshalJSONObject(raw)
	if err != nil {
		return raw, fmt.Errorf("refuse malformed OpenCode settings: %w", err)
	}
	agents, _ := root["agent"].(map[string]any)
	eligible := make([]string, 0, len(names))
	for _, name := range names {
		def, _ := agents[name].(map[string]any)
		if def["__managed_by"] == "gentle-ai/sdd" {
			eligible = append(eligible, name)
		}
	}
	if len(eligible) == 0 {
		return raw, nil
	}
	if !strings.HasSuffix(path, ".jsonc") && json.Valid(raw) {
		for _, name := range eligible {
			delete(agents[name].(map[string]any), "__managed_by")
		}
		encoded, err := MarshalJSONPreservingPermissions(raw, root)
		if err != nil {
			return nil, err
		}
		return append(encoded, '\n'), nil
	}
	text := string(raw)
	if topLevelJSONCKeyCount(text, "agent") != 1 {
		return raw, fmt.Errorf("duplicate OpenCode agent key")
	}
	_, start, end, ok := topLevelJSONCPropertyValueRange(text, "agent")
	if !ok {
		return raw, fmt.Errorf("missing OpenCode agent object")
	}
	agentText := text[start:end]
	for _, name := range eligible {
		if topLevelJSONCKeyCount(agentText, name) != 1 {
			return raw, fmt.Errorf("duplicate OpenCode agent %q", name)
		}
		_, a, b, ok := topLevelJSONCPropertyValueRange(agentText, name)
		if !ok {
			return raw, fmt.Errorf("missing OpenCode agent %q", name)
		}
		defText := agentText[a:b]
		if topLevelJSONCKeyCount(defText, "__managed_by") != 1 {
			return raw, fmt.Errorf("duplicate OpenCode ownership marker in %q", name)
		}
		key, value, finish, ok := topLevelJSONCPropertyValueRange(defText, "__managed_by")
		if !ok {
			return raw, fmt.Errorf("missing OpenCode ownership marker in %q", name)
		}
		// Refuse comments in the property's syntax or immediately before its key:
		// deleting the property would otherwise silently discard user notes.
		colon := scanJSONCWhitespaceAndComments(defText, key+len(strconvQuote("__managed_by")))
		previous := key - 1
		for previous >= 0 && isJSONWhitespace(defText[previous]) {
			previous--
		}
		boundary := previous
		for boundary >= 0 && defText[boundary] != ',' && defText[boundary] != '{' {
			boundary--
		}
		if strings.Contains(defText[key+len(strconvQuote("__managed_by")):colon], "/") ||
			strings.Contains(defText[colon+1:value], "/") ||
			strings.Contains(defText[boundary+1:key], "/") {
			return raw, fmt.Errorf("refuse to remove OpenCode marker with attached comment in %q", name)
		}
		// The property value is a JSON string. Its scanner may include an
		// adjacent line comment in the value range; locate the closing quote
		// independently before deciding which bytes are safe to remove.
		closing := value + 1
		for closing < len(defText) {
			if defText[closing] == '\\' {
				closing += 2
				continue
			}
			if defText[closing] == '"' {
				closing++
				break
			}
			closing++
		}
		if closing > finish || strings.Contains(defText[closing:finish], "/") {
			return raw, fmt.Errorf("refuse to remove OpenCode marker with attached comment in %q", name)
		}
		// Include a following comma when present, otherwise the preceding comma.
		after := scanJSONCWhitespaceAndComments(defText, finish)
		if after < len(defText) && defText[after] == ',' {
			// A comment between the value and comma may belong to the user.
			// Refuse rather than deleting it with the marker property.
			if strings.Contains(defText[finish:after], "/") {
				return raw, fmt.Errorf("refuse to remove OpenCode marker with attached comment in %q", name)
			}
			finish = after + 1
		} else {
			before := key - 1
			for before >= 0 && isJSONWhitespace(defText[before]) {
				before--
			}
			if before >= 0 && defText[before] == ',' {
				key = before
			}
		}
		agentText = agentText[:a] + defText[:key] + defText[finish:] + agentText[b:]
	}
	return []byte(text[:start] + agentText + text[end:]), nil
}

// JSONCTopLevelKeyIsEscaped reports whether the decoded top-level key is
// present only under an escaped spelling (for example "\u0061gent"). The JSONC
// text rewrite cannot locate such a key, so MergeOpenCodeJSONCObjects refuses
// to touch it; callers use this to refuse before mutating any other file.
// Unparseable documents report false.
func JSONCTopLevelKeyIsEscaped(raw []byte, key string) bool {
	root, err := unmarshalJSONObject(raw)
	if err != nil {
		return false
	}
	return escapedTopLevelJSONCKey(string(raw), root, key)
}

func escapedTopLevelJSONCKey(content string, decoded map[string]any, key string) bool {
	_, present := decoded[key]
	return present && topLevelJSONCKeyCount(content, key) == 0
}

// JSONCTopLevelValueHasComments reports whether replacing the named value
// would discard a comment. Comments elsewhere in the document remain safe.
func JSONCTopLevelValueHasComments(raw []byte, key string) bool {
	text := string(raw)
	if topLevelJSONCKeyCount(text, key) != 1 {
		return false
	}
	start, end, ok := topLevelJSONCValueRange(text, key)
	if !ok {
		return false
	}
	value := []byte(text[start:end])
	return !bytes.Equal(value, stripJSONComments(value))
}

// JSONCAgentHasComments reports whether rewriting the agent value would erase
// user comments. Callers must refuse before mutating any other files when this
// subtree cannot be safely edited with the current JSONC merge machinery.
func JSONCAgentHasComments(raw []byte) bool {
	return JSONCTopLevelValueHasComments(raw, "agent")
}

func RemoveJSONAgentTools(raw []byte, names ...string) ([]byte, error) {
	root, err := unmarshalJSONObject(raw)
	if err != nil {
		return raw, nil
	}
	agents, _ := root["agent"].(map[string]any)
	changed := false
	for _, name := range names {
		if agent, ok := agents[name].(map[string]any); ok {
			if _, exists := agent["tools"]; exists {
				delete(agent, "tools")
				changed = true
			}
		}
	}
	if !changed {
		return raw, nil
	}
	encoded, err := MarshalJSONPreservingPermissions(raw, root)
	if err != nil {
		return nil, err
	}
	return withJSONBOMOf(raw, append(encoded, '\n')), nil
}

func normalizeJSON(raw []byte) []byte {
	_, raw = splitJSONBOM(raw)
	withoutComments := stripJSONComments(raw)
	return stripTrailingCommas(withoutComments)
}

func stripJSONComments(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	inString := false
	escaped := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(raw); i++ {
		ch := raw[i]

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
				out = append(out, ch)
			}
			continue
		}

		if inBlockComment {
			if ch == '*' && i+1 < len(raw) && raw[i+1] == '/' {
				inBlockComment = false
				i++
			}
			continue
		}

		if inString {
			out = append(out, ch)
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}

		if ch == '"' {
			inString = true
			out = append(out, ch)
			continue
		}

		if ch == '/' && i+1 < len(raw) {
			next := raw[i+1]
			if next == '/' {
				inLineComment = true
				i++
				continue
			}
			if next == '*' {
				inBlockComment = true
				i++
				continue
			}
		}

		out = append(out, ch)
	}

	return out
}

func stripTrailingCommas(raw []byte) []byte {
	out := make([]byte, 0, len(raw))
	inString := false
	escaped := false

	for i := 0; i < len(raw); i++ {
		ch := raw[i]

		if inString {
			out = append(out, ch)
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}

		if ch == '"' {
			inString = true
			out = append(out, ch)
			continue
		}

		if ch == ',' {
			j := i + 1
			for j < len(raw) {
				next := raw[j]
				if next == ' ' || next == '\t' || next == '\n' || next == '\r' {
					j++
					continue
				}
				if next == '}' || next == ']' {
					ch = 0
				}
				break
			}
		}

		if ch != 0 {
			out = append(out, ch)
		}
	}

	return out
}

// topLevelJSONCKeyCount counts exact top-level object keys without normalizing
// the document. It is intentionally narrow: callers only need to reject a
// duplicate key they are about to rewrite, while untouched duplicate keys remain
// user-owned and are left byte-for-byte intact.
func topLevelJSONCKeyCount(content, key string) int {
	count := 0
	inString, escaped, lineComment, blockComment := false, false, false, false
	depth := 0
	for i := 0; i < len(content); i++ {
		ch := content[i]
		if lineComment {
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if ch == '*' && i+1 < len(content) && content[i+1] == '/' {
				blockComment = false
				i++
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '/' && i+1 < len(content) {
			if content[i+1] == '/' {
				lineComment = true
				i++
				continue
			}
			if content[i+1] == '*' {
				blockComment = true
				i++
				continue
			}
		}
		if ch == '"' {
			if depth == 1 && strings.HasPrefix(content[i:], strconvQuote(key)) {
				end := i + len(strconvQuote(key))
				if end < len(content) && (isJSONWhitespace(content[end]) || content[end] == ':' || content[end] == '/') {
					end = scanJSONCWhitespaceAndComments(content, end)
					if end < len(content) && content[end] == ':' {
						count++
					}
				}
			}
			inString = true
			continue
		}
		if ch == '{' || ch == '[' {
			depth++
		} else if ch == '}' || ch == ']' {
			depth--
		}
	}
	return count
}

func upsertTopLevelJSONCValue(content, key, encodedValue string) string {
	if start, end, ok := topLevelJSONCValueRange(content, key); ok {
		return content[:start] + indentJSONCValue(encodedValue, valueIndent(content, start)) + content[end:]
	}
	insert := topLevelJSONCObjectEnd(content)
	if insert < 0 {
		return content
	}
	prefix := content[:insert]
	suffix := content[insert:]
	trimmedPrefix := strings.TrimRight(prefix, " \t\r\n")
	commentStrippedPrefix := strings.TrimSpace(string(stripJSONComments([]byte(trimmedPrefix))))
	needsComma := commentStrippedPrefix != "{" && !strings.HasSuffix(commentStrippedPrefix, ",")
	if needsComma {
		withComma := addCommaBeforeTrailingLineComment(trimmedPrefix)
		if withComma != trimmedPrefix {
			needsComma = false
		}
		trimmedPrefix = withComma
	}
	var b strings.Builder
	b.WriteString(trimmedPrefix)
	if needsComma && !strings.HasSuffix(trimmedPrefix, ",") {
		b.WriteString(",")
	}
	b.WriteString("\n  ")
	b.WriteString(strconvQuote(key))
	b.WriteString(": ")
	b.WriteString(indentJSONCValue(encodedValue, "  "))
	b.WriteString("\n")
	b.WriteString(suffix)
	return b.String()
}

func topLevelJSONCObjectEnd(content string) int {
	inString, escaped, lineComment, blockComment := false, false, false, false
	depth := 0
	for i := 0; i < len(content); i++ {
		ch := content[i]
		if lineComment {
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if ch == '*' && i+1 < len(content) && content[i+1] == '/' {
				blockComment = false
				i++
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '/' && i+1 < len(content) {
			if content[i+1] == '/' {
				lineComment = true
				i++
				continue
			}
			if content[i+1] == '*' {
				blockComment = true
				i++
				continue
			}
		}
		if ch == '"' {
			inString = true
			continue
		}
		if ch == '{' || ch == '[' {
			depth++
			continue
		}
		if ch == '}' || ch == ']' {
			depth--
			if depth == 0 && ch == '}' {
				return i
			}
		}
	}
	return -1
}

func addCommaBeforeTrailingLineComment(content string) string {
	commentStart := trailingLineCommentStart(content)
	if commentStart < 0 {
		return content
	}
	left := strings.TrimRight(content[:commentStart], " \t")
	if strings.HasSuffix(left, ",") {
		return content
	}
	return left + "," + content[len(left):]
}

func trailingLineCommentStart(content string) int {
	inString, escaped, lineComment, blockComment := false, false, false, false
	commentStart := -1
	for i := 0; i < len(content); i++ {
		ch := content[i]
		if lineComment {
			if ch == '\n' {
				lineComment = false
				commentStart = -1
			}
			continue
		}
		if blockComment {
			if ch == '*' && i+1 < len(content) && content[i+1] == '/' {
				blockComment = false
				i++
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '/' && i+1 < len(content) {
			if content[i+1] == '/' {
				lineComment = true
				commentStart = i
				i++
				continue
			}
			if content[i+1] == '*' {
				blockComment = true
				i++
				continue
			}
		}
		if ch == '"' {
			inString = true
		}
	}
	return commentStart
}

func topLevelJSONCValueRange(content, key string) (int, int, bool) {
	_, start, end, ok := topLevelJSONCPropertyValueRange(content, key)
	return start, end, ok
}

func topLevelJSONCPropertyValueRange(content, key string) (int, int, int, bool) {
	target := strconvQuote(key)
	inString, escaped, lineComment, blockComment := false, false, false, false
	depth := 0
	for i := 0; i < len(content); i++ {
		ch := content[i]
		if lineComment {
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if ch == '*' && i+1 < len(content) && content[i+1] == '/' {
				blockComment = false
				i++
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '/' && i+1 < len(content) {
			if content[i+1] == '/' {
				lineComment = true
				i++
				continue
			}
			if content[i+1] == '*' {
				blockComment = true
				i++
				continue
			}
		}
		if ch == '"' {
			if depth == 1 && strings.HasPrefix(content[i:], target) {
				j := i + len(target)
				j = scanJSONCWhitespaceAndComments(content, j)
				if j < len(content) && content[j] == ':' {
					start := j + 1
					for start < len(content) && isJSONWhitespace(content[start]) {
						start++
					}
					end := scanJSONCValueEnd(content, start)
					return i, start, end, true
				}
			}
			inString = true
			continue
		}
		if ch == '{' || ch == '[' {
			depth++
		} else if ch == '}' || ch == ']' {
			depth--
		}
	}
	return 0, 0, 0, false
}

// InsertJSONCStringMember prepends a missing member to an existing top-level
// object in decoded settings without rewriting its key, comments or values.
func InsertJSONCStringMember(raw []byte, object, key, value string) ([]byte, error) {
	if err := RejectDuplicateJSONKeys(raw); err != nil {
		return raw, err
	}
	bom, _ := splitJSONBOM(raw)
	s := string(raw)
	i := scanJSONCWhitespaceAndComments(s, len(bom))
	for i < len(s) && (s[i] == '{' || s[i] == ',') {
		i = scanJSONCWhitespaceAndComments(s, i+1)
		var name string
		dec := json.NewDecoder(strings.NewReader(s[i:]))
		if err := dec.Decode(&name); err != nil {
			break
		}
		colon := scanJSONCWhitespaceAndComments(s, i+int(dec.InputOffset()))
		i = scanJSONCWhitespaceAndComments(s, colon+1)
		if name == object && i < len(s) && s[i] == '{' {
			member := strconvQuote(key) + ": " + strconvQuote(value)
			first := scanJSONCWhitespaceAndComments(s, i+1)
			if first < len(s) && s[first] != '}' {
				member += ","
			}
			return []byte(s[:i+1] + member + s[i+1:]), nil
		}
		i = scanJSONCWhitespaceAndComments(s, scanJSONCValueEnd(s, i))
	}
	return raw, fmt.Errorf("cannot locate JSONC object %q", object)
}

func scanJSONCWhitespaceAndComments(content string, i int) int {
	for i < len(content) {
		if isJSONWhitespace(content[i]) {
			i++
			continue
		}
		if content[i] == '/' && i+1 < len(content) {
			switch content[i+1] {
			case '/':
				i += 2
				for i < len(content) && content[i] != '\n' {
					i++
				}
				continue
			case '*':
				i += 2
				for i+1 < len(content) && !(content[i] == '*' && content[i+1] == '/') {
					i++
				}
				if i+1 < len(content) {
					i += 2
				}
				continue
			}
		}
		return i
	}
	return i
}

func scanJSONCValueEnd(content string, start int) int {
	inString, escaped, lineComment, blockComment := false, false, false, false
	depth := 0
	for i := start; i < len(content); i++ {
		ch := content[i]
		if lineComment {
			if ch == '\n' {
				lineComment = false
			}
			continue
		}
		if blockComment {
			if ch == '*' && i+1 < len(content) && content[i+1] == '/' {
				blockComment = false
				i++
			}
			continue
		}
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '/' && i+1 < len(content) {
			if content[i+1] == '/' {
				lineComment = true
				i++
				continue
			}
			if content[i+1] == '*' {
				blockComment = true
				i++
				continue
			}
		}
		if ch == '"' {
			inString = true
			continue
		}
		if ch == '{' || ch == '[' {
			depth++
			continue
		}
		if ch == '}' || ch == ']' {
			if depth == 0 {
				return trimTrailingJSONWhitespace(content, start, i)
			}
			depth--
			continue
		}
		if depth == 0 && ch == ',' {
			return trimTrailingJSONWhitespace(content, start, i)
		}
	}
	return trimTrailingJSONWhitespace(content, start, len(content))
}

func valueIndent(content string, start int) string {
	lineStart := strings.LastIndex(content[:start], "\n") + 1
	indent := content[lineStart:start]
	return indent[:len(indent)-len(strings.TrimLeft(indent, " \t"))]
}

func indentJSONCValue(value, indent string) string {
	return strings.ReplaceAll(value, "\n", "\n"+indent)
}

func isJSONWhitespace(ch byte) bool { return ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' }

func trimTrailingJSONWhitespace(content string, start, end int) int {
	for end > start && isJSONWhitespace(content[end-1]) {
		end--
	}
	return end
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// replacesentinel is the key used in an overlay map to signal that the parent
// key should be replaced atomically rather than deep-merged. When mergeObjects
// encounters a nested map whose only key is "__replace__", the value stored
// under that key is used verbatim as the replacement — the corresponding base
// value is discarded entirely.
//
// Example overlay that forces atomic replacement of mcp.engram:
//
//	{"mcp": {"engram": {"__replace__": {"command": [...], "type": "local"}}}}
const replacesentinel = "__replace__"

// asSentinel checks if v is a map with exactly one key "__replace__".
// If so, it returns the replacement value and true. Otherwise it returns nil, false.
func asSentinel(v any) (any, bool) {
	m, isMap := v.(map[string]any)
	if !isMap {
		return nil, false
	}
	if replacement, hasSentinel := m[replacesentinel]; hasSentinel && len(m) == 1 {
		return replacement, true
	}
	return nil, false
}

func mergeObjects(base map[string]any, overlay map[string]any) map[string]any {
	return mergeObjectScope(base, overlay, false, true)
}

func mergeObjectScope(base map[string]any, overlay map[string]any, permission, protect bool) map[string]any {
	result := make(map[string]any, len(base)+len(overlay))
	for key, value := range base {
		result[key] = value
	}

	for key, overlayValue := range overlay {
		// A generated overlay must not loosen an existing scalar restriction,
		// including when an agent permission object replaces a scalar deny.
		if action, ok := result[key].(string); ok && protect && (permission || key == "permission") {
			if action == "deny" || (action == "ask" && overlayValue != "deny") {
				continue
			}
		}
		// A scalar allow/ask cannot safely replace an ordered rule object:
		// it could erase a deny anywhere in that object.
		if _, ok := result[key].(map[string]any); ok && protect && (permission || key == "permission") {
			if overlayValue == "allow" || overlayValue == "ask" {
				continue
			}
		}
		// Check for the replace sentinel: if the overlay value is a map with
		// exactly one key "__replace__", use the sentinel's value verbatim —
		// regardless of whether the key exists in base. This allows callers to
		// force atomic replacement of a nested object instead of deep-merging.
		if replacement, isSentinel := asSentinel(overlayValue); isSentinel {
			result[key] = replacement
			continue
		}

		baseValue, ok := result[key]
		if !ok {
			// Even when there is no base value, recurse into overlay maps so
			// that any nested __replace__ sentinels are unwrapped before
			// they reach the output.
			if overlayMap, isMap := overlayValue.(map[string]any); isMap {
				result[key] = mergeObjectScope(map[string]any{}, overlayMap, permission || key == "permission", protect)
			} else {
				result[key] = overlayValue
			}
			continue
		}

		baseMap, baseIsMap := baseValue.(map[string]any)
		overlayMap, overlayIsMap := overlayValue.(map[string]any)
		if baseIsMap && overlayIsMap {
			result[key] = mergeObjectScope(baseMap, overlayMap, permission || key == "permission", protect)
			continue
		}

		result[key] = overlayValue
	}

	return result
}
