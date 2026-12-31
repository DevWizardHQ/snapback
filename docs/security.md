# Security

## Password or key

Every backup is encrypted on your server before it is uploaded. You choose how for each job.

| | Password (default) | Key pair |
|---|---|---|
| On the server | the password | only the public key |
| Someone who breaks into the server | can open the backups | cannot open them |
| Restore on the same server | asks nothing | asks for the private key |
| You lose it, but the server lives | still works | the backups can never be opened |
| You lose it, and the server too | the backups can never be opened | the backups can never be opened |

Think of a key pair as a letter box: the public key is the slot, and anyone may put letters in. The private key is the
only thing that opens the box, and it is not on the server.

Snapback makes the password or the key pair for you and shows the secret part once. The job does not run until you have
given it back from where you saved it. Save it in a password manager, not on the server.

To use one key for many servers, make it on your own computer and give each server the public half:

```bash
age-keygen -o snapback-key.txt
sudo snapback job add shop --path /var/www --public-key age1...
```

When you change a password with `snapback job edit shop --new-password`, the old one is kept in the secrets file, because
older backups still need it.

## How secrets are handled

- `config.toml` holds settings, `secrets.toml` holds passwords and keys. Only their owner can read them (mode `0600`).
  If the mode is looser, Snapback corrects it and tells you.
- Secrets are never taken from the command line, where other users could see them, and never passed on to other programs
  that way. They do not appear in logs, notifications, errors or `config show`.
- Private keys are never written to disk by Snapback.

## What is not protected

- Next to each backup is a small `.json` file that is **not** encrypted, so that backups can be listed without a
  password. It holds the server name, job name, dates, sizes, and the names of databases and top-level folders.
- Whoever has root on the server can read the databases and files themselves, and with a password job, the backups.
- The storage key on the server can delete backups. Turn on versioning or object lock at your storage provider to guard
  against that.

## Report a problem

See the [security policy](../SECURITY.md).
