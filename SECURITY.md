# Security

## Report a vulnerability

Please report it privately through GitHub: [open a private report](https://github.com/rioam2/rusticle-s3-glacier-backup/security/advisories/new), or choose **Report a vulnerability** on the repository's **Security** tab. Don't open a public issue or pull request for it.

Include:

- what an attacker could do, and what they need first, such as the backup key or access to your network
- the steps to reproduce it
- the version or commit you run, and how you run it, for example behind a reverse proxy
- a fix, if you have one in mind

Leave out real secrets: AWS keys, passwords, the recovery kit and your AWS account ID.

## Supported versions

Every release is a beta. Only the newest release and the latest commit on `main` are supported, so check that the problem is still there.

## Known limits

[What protects your backups, and what doesn't](docs/guides/security.md) and [Keep it safe](README.md#keep-it-safe) describe the known limits. A way around the protection they describe is worth a report.
