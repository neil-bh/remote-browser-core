## What and why

<!-- One or two sentences. Link the issue or discussion if there is one. -->

## Checklist

- [ ] `tools/check` passes locally (the gate; it runs the tests of both halves)
- [ ] New or changed behaviour has a test
- [ ] The contract is unchanged (command names and arguments, exit codes 4, 5 and 6, the plugin rule, the
      configuration keys), or the change to it is called out above and was discussed first
- [ ] Docs updated if behaviour, a command or a setting changed (`README.md`, `docs/`, `CHANGELOG.md`)
- [ ] `THIRD_PARTY_NOTICES.md` regenerated with `tools/notices` if a dependency changed
- [ ] Nothing personal or specific to one host or organisation: no secrets, private hostnames, addresses or paths
- [ ] No stealth or wall evasion, and nothing that bypasses or weakens the permission gate (see `SECURITY.md`)
- [ ] I am happy for this to be licensed under the MIT licence, as described in `CONTRIBUTING.md`

Changes to the app that only Windows can show (docking, hiding the browser, self-install) need a note on how you
checked them.
