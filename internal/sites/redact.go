package sites

import (
	"encoding/json"
	"regexp"
	"strings"
)

const (
	// RedactedMarker replaces sensitive values in AI-facing outputs by default.
	RedactedMarker = "«redacted»"
	// RedactionHintText explains how a human can opt out per site if needed.
	RedactionHintText = "Secret values were redacted as «redacted». To allow AI access on this site, set allow_ai_secrets = true in sleek.site.toml."
)

var (
	secretKeyNameRe = regexp.MustCompile(`(?i)(key|secret|token|password|passwd|license|api)`)
	secretColumnRe  = regexp.MustCompile(`(?i)^(user_pass|user_activation_key|session_tokens)$|(?i)(password|passwd|secret|token|api_key|private_key|license_key)`)

	knownSecretOptionNames = map[string]bool{
		"woocommerce_stripe_settings":      true,
		"woocommerce_paypal_settings":      true,
		"woocommerce_ppec_paypal_settings": true,
		"woocommerce_ppcp-gateway_settings": true,
		"wp_mail_smtp":                     true,
		"fluentmail-settings":              true,
		"postman_options":                  true,
		"mailgun":                          true,
		"edd_settings":                     true,
		"et_automatic_updates_options":     true,
		"acf_pro_license":                  true,
		"elementor_pro_license_key":        true,
		"smtp_mailer_options":              true,
	}

	// Inline patterns for redacting leaked credentials in logs or free-form CLI stdout.
	inlineSecretPatterns = []*regexp.Regexp{
		// WordPress phpass / bcrypt hashes
		regexp.MustCompile(`(\$wp)?\$2[aby]\$\d{2}\$[./A-Za-z0-9]{53}`),
		regexp.MustCompile(`\$P\$[./A-Za-z0-9]{31}`),
		// Stripe / OpenAI / GitHub / AWS style keys
		regexp.MustCompile(`\b(?:sk|rk|pk)_(?:live|test)_[A-Za-z0-9]{12,}\b`),
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		// Authorization Bearer tokens
		regexp.MustCompile(`(?i)(Authorization\s*:\s*Bearer\s+)[^\s"']+`),
		// Key-value assignments in logs (password=..., api_key=..., token=..., secret=...)
		regexp.MustCompile(`(?i)((?:api[_-]?key|secret[_-]?key|access[_-]?token|auth[_-]?token|password|passwd|mysql_pwd|db_password|user_pass|session_tokens)\s*[:=]\s*["']?)([^\s"',;}\]]+)`),
	}
)

// IsSecretKeyName reports whether an option name, meta key, or config constant should be redacted by default.
func IsSecretKeyName(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return false
	}
	if n == "user_pass" || n == "user_activation_key" || n == "session_tokens" || n == "db_password" {
		return true
	}
	if knownSecretOptionNames[n] {
		return true
	}
	if strings.HasSuffix(n, "_salt") || strings.HasSuffix(n, "_key") {
		return true
	}
	return secretKeyNameRe.MatchString(n)
}

// IsSecretColumnName reports whether a database column name always contains secrets.
func IsSecretColumnName(col string) bool {
	return secretColumnRe.MatchString(strings.TrimSpace(col))
}

// RedactDBRows redacts sensitive columns, option values, meta values, and secret-looking strings in place.
// Returns the number of redacted cells.
func RedactDBRows(columns []string, rows []map[string]any) int {
	return RedactDBRowsWithKnownSecrets(columns, rows, nil)
}

// RedactDBRowsWithKnownSecrets redacts sensitive columns, option/meta keys, inline patterns,
// and exact known secret values across every cell. Returns the number of redacted cells.
func RedactDBRowsWithKnownSecrets(columns []string, rows []map[string]any, knownSecrets []string) int {
	redacted := 0
	for _, row := range rows {
		// Check key/value pair tables: wp_options (option_name/option_value) and wp_*meta (meta_key/meta_value).
		optName := stringVal(row["option_name"])
		if optName != "" && IsSecretKeyName(optName) {
			if _, ok := row["option_value"]; ok && stringVal(row["option_value"]) != "" {
				row["option_value"] = RedactedMarker
				redacted++
			}
		}
		metaKey := stringVal(row["meta_key"])
		if metaKey != "" && IsSecretKeyName(metaKey) {
			if _, ok := row["meta_value"]; ok && stringVal(row["meta_value"]) != "" {
				row["meta_value"] = RedactedMarker
				redacted++
			}
		}

		for _, col := range columns {
			val, exists := row[col]
			if !exists || val == nil {
				continue
			}
			s := stringVal(val)
			if s == "" || s == RedactedMarker {
				continue
			}
			if IsSecretColumnName(col) {
				row[col] = RedactedMarker
				redacted++
				continue
			}
			if looksLikeSecretValue(s) {
				row[col] = RedactedMarker
				redacted++
				continue
			}
			if len(knownSecrets) > 0 {
				if cleaned, changed := RedactKnownSecrets(s, knownSecrets); changed {
					row[col] = cleaned
					redacted++
				}
			}
		}
	}
	return redacted
}

// IsBlockedMCPWPCLICommand reports whether a WP-CLI invocation executes arbitrary PHP code
// (eval, eval-file, shell, or --exec/--require flags) that can bypass secret redaction over MCP.
func IsBlockedMCPWPCLICommand(args []string) (string, bool) {
	// Always scan all arguments for global PHP-exec flags (--exec, --require) regardless of position.
	for _, raw := range args {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower == "--exec" || strings.HasPrefix(lower, "--exec=") {
			return "--exec", true
		}
		if lower == "--require" || strings.HasPrefix(lower, "--require=") {
			return "--require", true
		}
	}
	// Flags that consume the following argument as their value when not using '='.
	valueFlags := map[string]bool{
		"--path": true, "--url": true, "--user": true, "--http": true, "--ssh": true,
		"--context": true, "--skip-plugins": true, "--skip-themes": true, "--skip-packages": true,
		"--exec": true, "--require": true,
	}
	skipNext := false
	for _, raw := range args {
		a := strings.TrimSpace(raw)
		if a == "" {
			continue
		}
		if skipNext {
			skipNext = false
			continue
		}
		lower := strings.ToLower(a)
		if strings.HasPrefix(a, "-") {
			if !strings.Contains(a, "=") && valueFlags[lower] {
				skipNext = true
			}
			continue
		}
		// First non-flag positional token is the WP-CLI root subcommand.
		switch lower {
		case "eval", "eval-file", "shell":
			return lower, true
		default:
			return "", false
		}
	}
	return "", false
}

// RedactWPCLIOutput applies default AI secret redaction to WP-CLI stdout based on the executed subcommand.
func RedactWPCLIOutput(args []string, stdout string) (string, bool) {
	if strings.TrimSpace(stdout) == "" {
		return stdout, false
	}
	cleanArgs := stripWPFlags(args)
	if len(cleanArgs) >= 3 && strings.EqualFold(cleanArgs[0], "option") && strings.EqualFold(cleanArgs[1], "get") {
		if IsSecretKeyName(cleanArgs[2]) {
			return RedactedMarker + "\n", true
		}
	}
	if len(cleanArgs) >= 3 && strings.EqualFold(cleanArgs[0], "config") && strings.EqualFold(cleanArgs[1], "get") {
		if IsSecretKeyName(cleanArgs[2]) {
			return RedactedMarker + "\n", true
		}
	}
	if len(cleanArgs) >= 2 && strings.EqualFold(cleanArgs[0], "config") && strings.EqualFold(cleanArgs[1], "list") {
		if out, changed := redactKeyValueOutput(stdout, "name", "value"); changed {
			return out, true
		}
	}
	if len(cleanArgs) >= 4 && strings.EqualFold(cleanArgs[0], "user") && strings.EqualFold(cleanArgs[1], "meta") && strings.EqualFold(cleanArgs[2], "get") {
		if IsSecretKeyName(cleanArgs[3]) {
			return RedactedMarker + "\n", true
		}
	}
	if len(cleanArgs) >= 2 && strings.EqualFold(cleanArgs[0], "option") && strings.EqualFold(cleanArgs[1], "list") {
		if out, changed := redactKeyValueOutput(stdout, "option_name", "option_value"); changed {
			return out, true
		}
	}
	if len(cleanArgs) >= 3 && strings.EqualFold(cleanArgs[0], "user") && strings.EqualFold(cleanArgs[1], "meta") && strings.EqualFold(cleanArgs[2], "list") {
		if out, changed := redactKeyValueOutput(stdout, "meta_key", "meta_value"); changed {
			return out, true
		}
	}
	if len(cleanArgs) >= 2 && strings.EqualFold(cleanArgs[0], "user") && (strings.EqualFold(cleanArgs[1], "get") || strings.EqualFold(cleanArgs[1], "list")) {
		if out, changed := redactKeyValueOutput(stdout, "Field", "Value"); changed {
			return out, true
		}
	}
	return RedactLogContent(stdout)
}

// RedactKnownSecrets replaces exact occurrences of known local secrets (and their JSON-escaped forms)
// with RedactedMarker.
func RedactKnownSecrets(content string, knownSecrets []string) (string, bool) {
	if content == "" || len(knownSecrets) == 0 {
		return content, false
	}
	changed := false
	for _, sec := range knownSecrets {
		if len(sec) < 6 {
			continue
		}
		if strings.Contains(content, sec) {
			content = strings.ReplaceAll(content, sec, RedactedMarker)
			changed = true
		}
		// Also strip JSON-escaped representation if different (e.g. quotes/backslashes inside JSON output).
		if jb, err := json.Marshal(sec); err == nil && len(jb) > 2 {
			escaped := string(jb[1 : len(jb)-1])
			if escaped != sec && len(escaped) >= 6 && strings.Contains(content, escaped) {
				content = strings.ReplaceAll(content, escaped, RedactedMarker)
				changed = true
			}
		}
	}
	return content, changed
}

// RedactLogWithKnownSecrets applies both pattern-based log redaction and exact known-secret redaction.
func RedactLogWithKnownSecrets(content string, knownSecrets []string) (string, bool) {
	cleaned, ch1 := RedactLogContent(content)
	cleaned, ch2 := RedactKnownSecrets(cleaned, knownSecrets)
	return cleaned, ch1 || ch2
}

// RedactLogContent redacts secret tokens, password hashes, and sensitive key=value assignments in log output.
func RedactLogContent(content string) (string, bool) {
	if content == "" {
		return content, false
	}
	orig := content
	for idx, re := range inlineSecretPatterns {
		switch idx {
		case 5, 6:
			content = re.ReplaceAllString(content, "${1}"+RedactedMarker)
		default:
			content = re.ReplaceAllString(content, RedactedMarker)
		}
	}
	return content, content != orig
}

func redactKeyValueOutput(stdout, keyField, valField string) (string, bool) {
	trimmed := strings.TrimSpace(stdout)
	// Handle JSON array/object output (`--format=json`).
	if strings.HasPrefix(trimmed, "[") {
		var arr []map[string]any
		if err := json.Unmarshal([]byte(trimmed), &arr); err == nil {
			changed := false
			for _, item := range arr {
				k := stringVal(item[keyField])
				if k != "" && IsSecretKeyName(k) {
					if _, ok := item[valField]; ok {
						item[valField] = RedactedMarker
						changed = true
					}
				}
				for col, v := range item {
					if IsSecretColumnName(col) && stringVal(v) != "" {
						item[col] = RedactedMarker
						changed = true
					}
				}
			}
			if changed {
				if b, err := json.Marshal(arr); err == nil {
					return string(b) + "\n", true
				}
			}
		}
	} else if strings.HasPrefix(trimmed, "{") {
		var obj map[string]any
		if err := json.Unmarshal([]byte(trimmed), &obj); err == nil {
			changed := false
			for col, v := range obj {
				if (IsSecretColumnName(col) || IsSecretKeyName(col)) && stringVal(v) != "" {
					obj[col] = RedactedMarker
					changed = true
				}
			}
			if changed {
				if b, err := json.Marshal(obj); err == nil {
					return string(b) + "\n", true
				}
			}
		}
	}

	// Handle tabular / TSV / CSV / YAML WP-CLI output.
	lines := strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n")
	changed := false
	inSecretYAMLItem := false
	for i, line := range lines {
		if strings.Contains(line, "\t") {
			parts := strings.Split(line, "\t")
			if len(parts) >= 2 && IsSecretKeyName(parts[0]) && strings.TrimSpace(parts[1]) != "" {
				parts[1] = RedactedMarker
				lines[i] = strings.Join(parts, "\t")
				changed = true
				continue
			}
		}
		if strings.HasPrefix(line, "|") && strings.HasSuffix(line, "|") {
			cols := strings.Split(line, "|")
			if len(cols) >= 4 && IsSecretKeyName(cols[1]) && strings.TrimSpace(cols[2]) != "" {
				cols[2] = " " + RedactedMarker + " "
				lines[i] = strings.Join(cols, "|")
				changed = true
				continue
			}
		}
		// YAML list items (e.g. `  name: DB_PASSWORD` followed by `  value: ...`)
		trimmedLine := strings.TrimSpace(line)
		if strings.HasPrefix(trimmedLine, "- ") {
			inSecretYAMLItem = false
			trimmedLine = strings.TrimSpace(strings.TrimPrefix(trimmedLine, "- "))
		}
		if colon := strings.IndexByte(trimmedLine, ':'); colon > 0 {
			k := strings.TrimSpace(trimmedLine[:colon])
			v := strings.TrimSpace(trimmedLine[colon+1:])
			if strings.EqualFold(k, keyField) {
				inSecretYAMLItem = IsSecretKeyName(strings.Trim(v, `"'`))
			} else if inSecretYAMLItem && strings.EqualFold(k, valField) && v != "" {
				idx := strings.Index(line, ":")
				lines[i] = line[:idx+1] + " " + RedactedMarker
				changed = true
				continue
			}
		}
	}
	res := strings.Join(lines, "\n")
	res2, inlineChanged := RedactLogContent(res)
	return res2, changed || inlineChanged
}

func stripWPFlags(args []string) []string {
	var out []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func looksLikeSecretValue(s string) bool {
	if strings.HasPrefix(s, "$P$B") || strings.HasPrefix(s, "$wp$2y$") || strings.HasPrefix(s, "$2y$10$") {
		return true
	}
	for i := 0; i <= 4; i++ {
		if inlineSecretPatterns[i].MatchString(s) {
			return true
		}
	}
	return false
}

func stringVal(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
