# Security policy

## Reporting a problem

Email devwizard24@gmail.com with the subject "Snapback security". Please do not open a public issue.

Include the version, the operating system, what an attacker could do, and a small example with made-up data. Leave out
real passwords, keys, backups and logs that have not been cleaned. If a real secret was exposed, change it first.

## Supported versions

Fixes go into the newest stable release. v1 stores its settings in a file other users may be able to read; if you still
run it, limit that file with `chmod 600` and change the passwords in it.

How Snapback protects your data, and what it does not protect against, is described in [docs/security.md](docs/security.md).
