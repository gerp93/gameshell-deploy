# Script tests

Tests for `create.sh`, `delete.sh`, `redeploy.sh`, `funnel.sh` and
`targets/holocron.sh`. They run the real scripts against stand-ins for `doctl`,
`ssh`, `scp` and `git`, so nothing touches a cloud account, the network, or your own
`~/.ssh` and gpg keys.

```bash
./tests/run.sh               # everything
./tests/run.sh redeploy_do   # only files whose name contains this
```

They need `bash`, `git`, `gpg` and `jq` (the tier and region tests skip without
`jq`). On Windows run them in WSL, which is also where the GUI runs the scripts:
`wsl bash tests/run.sh`. CI runs them on every pull request.

## What they are for

They pin down what the scripts do **today**, so a refactor that changes behavior
shows up as a failing test. Where today's behavior looks wrong, the test says so in
a comment and pins it anyway (search for `KNOWN BUG` or `Today`); fix the script and
update that test in the same change.

## How a test works

Each `test_*` function gets a fresh sandbox: a copy of the scripts and `templates/`,
an empty `games/`, a throwaway `$HOME` and `GNUPGHOME`, and `tests/stubs/stub`
installed on `PATH` as each external command.

```bash
test_existing_app_stops_after_the_droplet_without_creating_the_app() {
	setup_deploy                                           # config + a clean-account stub set
	on doctl 'apps list --format=Spec.Name --no-header' 0 'my-game\n'   # newest rule wins
	deploy                                                 # run_script create.sh ...
	assert_rc 1
	assert_out_has "App already exists"
	assert_not_called 'doctl apps create*'
}
```

- `on CMD GLOB CODE [OUTPUT]` answers calls to `CMD` whose arguments match `GLOB`.
  For `ssh` the glob also matches the decoded remote script (the holocron target
  sends its scripts as base64). A call nothing matches is logged `UNSTUBBED` and
  fails with 99, so a script that starts doing something new is noticed.
- Files passed to doctl as `--spec=` / `--user-data-file=` are snapshotted under
  `$STUB_DIR/files/` (the scripts delete them on exit); data piped to `ssh` is kept
  as `$STUB_DIR/stdin.N`; remote scripts as `$STUB_DIR/scripts/N.sh`.
- Real `gpg` is used for backups (passphrase `pw`), so the encrypt/decrypt round trip
  is genuine.
- `assert_no_leftovers` checks the scripts removed their temp files, which hold
  secrets while a deploy runs.

## What they cannot show

The stand-ins prove the scripts make the right calls in the right order and render
the right files. They cannot prove how DigitalOcean, the Holocron box, Docker or
MariaDB really behave. A change to a script is only fully checked by a real run
against a throwaway account or box.
