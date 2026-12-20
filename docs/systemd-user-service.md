# Perekat as a systemd user service

The daemon keeps links to devices, so it is meant to run for the whole
session. A **user** unit (not a system one) is right: it runs as you, with
your home, your config directory and your devices.

## Install

The template is `packaging/perekat.service`. `@BINDIR@` is replaced at install
time, the same way as in `perekat.desktop`.

```sh
BINDIR="$HOME/.local/bin"
mkdir -p ~/.config/systemd/user
sed "s|@BINDIR@|$BINDIR|" packaging/perekat.service \
  > ~/.config/systemd/user/perekat.service
systemctl --user daemon-reload
systemctl --user enable --now perekat.service
```

If you installed with `packaging/install.sh`, `$BINDIR` is `$HOME/.local/bin`.

## Check it

```sh
systemctl --user status perekat.service
journalctl --user -u perekat.service -f
perekat devices
```

## Start at boot without logging in

A user unit starts with your session. To keep it running while you are
logged out, enable lingering once:

```sh
loginctl enable-linger "$USER"
```

## Stop or remove

```sh
systemctl --user disable --now perekat.service
rm ~/.config/systemd/user/perekat.service
systemctl --user daemon-reload
```
