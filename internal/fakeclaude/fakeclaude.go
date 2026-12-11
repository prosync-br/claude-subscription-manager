// Package fakeclaude is a shell stand-in for `claude -p`, used by tests.
//
// Each call bumps $CSM_FAKE_DIR/n and logs "config-dir|args|stdin" to
// $CSM_FAKE_DIR/log (newlines become spaces). For call N it then runs
// $CSM_FAKE_DIR/N.sh if present (in the working dir), and either writes a
// limit marker (N.limit present) or prints N.json.
package fakeclaude

const Script = `#!/bin/sh
d="$CSM_FAKE_DIR"
n=$(cat "$d/n" 2>/dev/null || echo 0); n=$((n+1)); echo "$n" > "$d/n"
settings=""; prev=""
for a in "$@"; do
  if [ "$prev" = "--settings" ]; then settings="$a"; fi
  prev="$a"
done
printf '%s|%s|%s\n' "${CLAUDE_CONFIG_DIR:-primary}" "$(printf '%s ' "$@" | tr '\n' ' ')" "$(cat | tr '\n' ' ' | sed 's/ *$//')" >> "$d/log"
if [ -f "$d/$n.sh" ]; then sh "$d/$n.sh"; fi
if [ -f "$d/$n.limit" ]; then
  marker=$(printf '%s' "$settings" | sed -n "s/.*'\(.*\)'.*/\1/p")
  printf '{"hook_event_name":"StopFailure","session_id":"x","transcript_path":""}' > "$marker"
  echo '{"is_error":true,"result":"limit"}'
  exit 1
fi
if [ -f "$d/$n.json" ]; then cat "$d/$n.json"; else echo '{"is_error":false,"result":"sem resposta"}'; fi
`

// Reply is a claude -p --output-format json result carrying structured.
func Reply(structured string) string {
	return `{"is_error":false,"result":"","session_id":"s","total_cost_usd":0.01,` +
		`"usage":{"input_tokens":100,"output_tokens":10,"cache_read_input_tokens":5,"cache_creation_input_tokens":7},` +
		`"structured_output":` + structured + `}`
}
