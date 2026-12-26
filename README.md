# wfc-server-FFC

Server for **Fossil Fighters: Champions** (Nintendo DS) and its Japanese version, スーパーカセキホリダー, so they can be
played online again: friend battles, Battle with Anyone, Team Plaza and Bonus Data, also between the two versions.

This is a **modified version** of [WiiLink24/wfc-server](https://github.com/WiiLink24/wfc-server), the open source
replacement for Nintendo Wi-Fi Connection by the WiiLink team, changed since November 2026. For other games, use the original.

- The code that runs is on the branch `release`.
- [FFC.md](FFC.md): what is different here and how each part works.
- [ffcbot/README.md](ffcbot/README.md): the Discord bot (its own Go module).
- [SECURITY.md](SECURITY.md): how to report a security problem. Please don't open a public issue for one.

Some notes name documents of "ffc-decomp" or "ffc-assets". Those are separate projects and not part of this repository.

## Setup
On a new Ubuntu 24.04 server, `deploy/vultr_setup.sh` does everything below; its first lines say how to run it.

By hand you need Go (the version in `go.mod` or newer) and PostgreSQL:

1. Create a PostgreSQL database and a user that owns it.
2. Import `schema.sql`. Messages that the role "wiilink" does not exist can be ignored: that is the original project's own user.
3. Copy `config_example.xml` to `config.xml` and fill it in. The server refuses to start with the example password or secret.
4. Run `go build`, then `./wwfc` in the same folder. The server adds its other tables by itself.

Tests: `go test ./...` here and in `ffcbot/`. The database tests need a throwaway PostgreSQL (see `.github/workflows/test.yml`).

## Licence
The code is under the [GNU AGPL 3.0](LICENSE). If you run a changed version for others, you have to offer them its source.

Game names, pictures and texts in `ffcbot/data` belong to their owners and are **not** covered by that licence. This is an
unofficial fan project, not connected with or endorsed by Nintendo or the game's makers.
