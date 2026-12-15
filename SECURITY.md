# Security policy

## Reporting a vulnerability

Please report security problems privately, through GitHub: on the repository's
**Security** tab, choose **Report a vulnerability**. Don't open a public issue.

Include what you found, how to reproduce it, and the output of `kauri version` and
`git --version`. You should get a reply within a week. Once a fix is released, the
advisory is published with credit to you, unless you'd rather not be named.

## Supported versions

Fixes go into the latest release only.

## Scope

Kauri runs git on your behalf, unattended, with your SSH keys. Things we treat as
vulnerabilities include:

- A repository URL, config file entry or origin that makes Kauri or git run a
  command, read or write files outside the mirror folder, or delete anything that
  isn't one of Kauri's mirrors.
- Credentials ending up in Kauri's config, state or log files.
- Anything that lets another local user read your mirrors or Kauri's files when they
  were created by Kauri.

A git or OpenSSH vulnerability itself should be reported to those projects.
