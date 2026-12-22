# Recall doc

`docs/recall.md` tells the reader to set the judge base URL and the key. It names `SDF_RECALL_API_KEY` as the default key variable. It says `TOKENROUTER_API_KEY` is read only when the caller passes `--judge-key-env TOKENROUTER_API_KEY`. It says there is no default base, and that `--judge-base-url` is an `https` URL or an `http` URL on localhost.

## Sub-features

- `doc-section` saves the `## LLM judge` section with its line numbers.
- `doc-default-key` keeps `SDF_RECALL_API_KEY` in the file.
- `doc-no-required-vendor` keeps the vendor key, the vendor host, and the baked-in model id out of the "default" and "required setup" sentences.

## How to get to it (user POV)

- Open `docs/recall.md` and read `## LLM judge`.

## Driving it with drive-recall

Preconditions:

- The repo root is the working directory, or `VERIFY_SDF_RECALL_ROOT` points at it.
- `$VERIFY_SDF_RECALL_EVIDENCE` exists.

- **Command.** Run `.grok/skills/verify-sdf-recall/scripts/drive-recall.sh recall-doc`. The script exits 0 and `result.txt` is `pass`.
- **Section.** `excerpt.txt` is the judge section with `file:line` prefixes.
- **Checks.** `checks.txt` lists `api.tokenrouter.com count: 0` and does not start with `forbidden:` or `missing:`.

## Gotchas

- The sentence that names `TOKENROUTER_API_KEY` is the optional `--judge-key-env` sentence. A drive that treats that sentence as a required setup is wrong.
- The reader chooses any `https` base URL. The page does not name `api.tokenrouter.com` as that URL.
