# JSON output of the CLI

Commands that accept `--json` print exactly one JSON document and nothing
else on standard output. Diagnostics still go to standard error, and the exit
code is unchanged: a failed command exits non-zero even though the error is
also in the document.

## Envelope

```json
{
  "version": 1,
  "command": "devices",
  "data": [ ... ]
}
```

```json
{
  "version": 1,
  "command": "pair",
  "error": { "message": "no device named \"phone\"; run `perekat devices` to see the names" }
}
```

| Field     | Type   | Meaning |
|-----------|--------|---------|
| `version` | int    | Shape version. `1` now; raised only for an incompatible change. |
| `command` | string | The command that answered, e.g. `devices` or `agent policy`. |
| `data`    | any    | The result. Absent when there is nothing to show. |
| `error`   | object | `{"message": "..."}`, present only when the command failed. A partial result may sit in `data` next to it (a failed `llm doctor` still lists what it found). |

Readers should ignore fields they do not know and check `error` rather than
the exit code when they need the reason.

## Where it applies

The envelope is used by the JSON output added in this change:

- `perekat version --json`
- `perekat devices --json`
- `perekat refresh --json`
- `perekat pair --json`, `unpair`, `remote`, `send`, `run`, `ping`, `ring`, `commands`
- `perekat relay [status|join|leave] --json`
- `perekat screen --json`, `perekat gesture --json`
- `perekat doctor --list --json`
- `perekat agent policy --json`
- `perekat llm doctor --json`
- `perekat profile list --json`
- `perekat config export|import|diff|validate --json`
- `perekat macro record|run|import --json`
- `perekat mcp doctor --json`

## Legacy shapes

Some commands already had JSON before the envelope, and their documents are
data formats that other tools read. They keep their shape:

- `perekat batch ... --json` prints the batch report (`version`, `operation`,
  `devices`, ...).
- `perekat audit tail|search --json` prints one journal entry per line;
  `audit verify --json` prints the verify report; `audit export --format json`
  prints an array.
- `perekat token ... --json` prints the token object.
- `perekat profile show|apply --json` prints the profile or the apply report.
- `perekat mcp install|test --json`, `perekat doctor --json`, and
  `perekat config export` without `--json` print their own documents.

Moving those to the envelope is a separate, breaking change.
