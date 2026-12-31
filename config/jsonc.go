package config

// applyJSONC applies entries to a JSONC document: JSON with // and /* */
// comments and trailing commas. Existing comments and formatting outside the
// changed parts are preserved; comments attached to removed entries are removed
// with them.
func applyJSONC(content string, entries []entry) (string, bool, error) {
	return applyJSONWithOptions(content, entries, jsonCOptions)
}
