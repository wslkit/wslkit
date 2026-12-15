# sock

`wslkit sock` gives a distribution the Windows SSH and GPG agents, and shows
its desktop notifications as Windows toasts. Your keys stay on Windows,
including hardware-backed ones, and Linux tools use them unchanged.

```
wslkit sock list
wslkit sock enable ssh-agent -d Ubuntu
wslkit sock status -d Ubuntu
```

It needs the [guest agent](agent.md) installed and its daemon running.

## Why this rather than copying keys

A key copied into a distribution is a key in two places, on a filesystem that
several tools can read and that a `wsl --export` will carry off the machine. A
hardware key cannot be copied at all.

Bridging means the private key never leaves Windows. The distribution gets a
Unix socket that speaks the agent protocol, and the agent on the Windows side
does the signing.

## Presets

Each preset creates a Unix socket inside the distribution and relays it to
something on Windows.

| Preset | Bridges | Sets |
|---|---|---|
| `ssh-agent` | the Windows OpenSSH agent, or anything on that named pipe | `SSH_AUTH_SOCK` |
| `gpg-agent` | the gpg4win agent | the GnuPG agent socket |
| `gpg-agent-ssh` | gpg4win's SSH support | `SSH_AUTH_SOCK` |
| `gpg-agent-extra` | the restricted gpg4win socket, for forwarding onward | the extra socket |
| `notify` | Linux desktop notifications (`notify-send`, anything using libnotify) to Windows toasts | nothing: the session bus finds it |

`wslkit sock list` prints what each one bridges on your machine, including where
it found your GnuPG home.

The `ssh-agent` preset works with anything that serves the standard named pipe,
which includes 1Password and several other agents as well as the one built into
Windows.

## Enabling one

```
wslkit sock enable ssh-agent -d Ubuntu
```

This writes a file into `/etc/profile.d` in the distribution that exports the
variable, and records the listener so the daemon knows to serve it. Open a new
shell in the distribution and `ssh-add -l` should list your Windows keys.

The name may come before or after the flags; both are things people type.

## Notifications

```
wslkit sock enable notify -d Ubuntu
notify-send "Build finished" "142 tests passed"
```

The preset installs a D-Bus activation file, so the first program that sends a
notification starts wslkit's notification server inside the distribution, as
you. It owns `org.freedesktop.Notifications` on your session bus and hands each
notification to the Windows daemon, which shows it as a toast from **WSL
(wslkit)**, with the distribution and the program on the attribution line.

What crosses is text: the summary, the body (markup removed) and the urgency.
Low urgency is silent and critical stays on screen longer. Icons, images,
sounds and action buttons stay behind, because their paths and callbacks mean
nothing on Windows. A notification that replaces an earlier one replaces its
toast instead of stacking.

It needs a session bus, which every systemd distribution has. On Debian and
Ubuntu, `notify-send` itself is in `libnotify-bin`. If the distribution already
runs a notification daemon (dunst, mako, a desktop's own), that one keeps the
name; stop it to use the toasts. To silence wslkit's toasts without disabling
the preset, turn off **WSL (wslkit)** in Settings > System > Notifications.

The agent has to be new enough to have the notification server; `sock enable
notify` says so, and `wslkit agent install -d <distro>` updates it.

## Disabling one

```
wslkit sock disable ssh-agent -d Ubuntu
```

Removes the listener and regenerates the profile script from what is left.
For `notify` it also removes the activation file and stops the server.

## When it does not work

```
wslkit sock status -d Ubuntu
wslkit agent status
```

A preset enabled while the daemon runs takes effect at once: the daemon reads
its allow list again when it changes.

The usual cause is that the Windows agent is not running. For OpenSSH that is
the `ssh-agent` service, which is disabled by default on Windows; for GnuPG it
is `gpg-connect-agent /bye`.

`sock enable` warns rather than refuses when it cannot find the named pipe,
because the agent may start later. It does refuse a missing GnuPG socket file,
because that one has to exist before there is anything to point at.

See [ADR 0010](https://github.com/wslkit/wslkit/blob/main/docs/decisions/0010-sock-presets.md)
for why presets and not a general forwarding mechanism.
