# piv-lock

Pure-Go (`CGO_ENABLED=0`) daemon that automatically locks your desktop session when a PIV smartcard is removed.

- Uses `pcsc.Watch` to react immediately to card insertions and removals.
- Probes the PIV applet without asking for a PIN (never touches PIN retry counters).
- Waits to arm until a matching PIV card is seen, so starting without a card inserted won't lock you out.
- Configurable **grace period** (default `2s`) — reinsert the card before it expires to cancel the lock.
- Optional pinning by **reader** (`--reader` / `PIV_READER`) or **CHUID Card UUID** (`--uuid`), or `--any-card`.
- Auto-detects `loginctl lock-session` (Fedora/GNOME/KDE/Wayland), GNOME `gdbus`, `xdg-screensaver`, macOS `pmset displaysleepnow`, or Windows `LockWorkStation` (or supply `--command`).

## Config (`~/.config/piv-lock/config.yaml`)

```yaml
reader: "Alcor Link AK9563"
grace: 2s
notify: true
```

## Usage

```sh
piv-lock status          # list readers and detected PIV cards
piv-lock config show     # inspect resolved settings & lock command
piv-lock test-lock       # verify locking works right now
piv-lock                 # run in foreground
```

### systemd user service (Fedora)

```sh
systemctl --user enable --now piv-lock.service
```

## License

MIT — see [LICENSE](LICENSE).
