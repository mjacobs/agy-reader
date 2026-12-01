# Running the watcher as a service

agy-reader **does not ship a daemon installer**. `--watch` is a long-running
loop that can run under your process manager. Linux users can follow the
[event-driven systemd installation guide](event-driven-startup.md), using
the tracked [service and path units](../deploy/systemd/). They start the reader
when Antigravity writes session data and stop it after both daemons go idle.
The examples below are alternatives for an always-on watcher.

## systemd (user service, Linux)

`~/.config/systemd/user/agy-reader.service`:

```ini
[Unit]
Description=agy-reader sync loop
After=default.target

[Service]
Type=simple
ExecStart=%h/.local/bin/agy-reader --watch
Restart=on-failure
RestartSec=30

[Install]
WantedBy=default.target
```

Enable with `systemctl --user enable --now agy-reader`.
This example assumes installation with `make install PREFIX="$HOME/.local"`.
Do not combine it with the event-driven service configuration.

## launchd (macOS)

Save the following as `~/Library/LaunchAgents/dev.mjacobs.agy-reader.plist`.
Use the logged-in user's LaunchAgent so the watcher can see that account's
`agy` processes. Replace both example paths with absolute paths on your Mac.

```xml
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN"
        "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
    <dict>
        <key>Label</key>
        <string>dev.mjacobs.agy-reader</string>
        <key>ProgramArguments</key>
        <array>
            <string>/path/to/agy-reader</string>
            <string>--watch</string>
            <string>--root</string>
            <string>/path/to/home/.gemini/antigravity-cli</string>
        </array>
        <key>RunAtLoad</key>
        <true/>
        <key>KeepAlive</key>
        <true/>
    </dict>
</plist>
```

Load and inspect the agent from your macOS login session:

```sh
launchctl bootstrap "gui/$(id -u)" "$HOME/Library/LaunchAgents/dev.mjacobs.agy-reader.plist"
launchctl print "gui/$(id -u)/dev.mjacobs.agy-reader"
```

Start `agy` as usual. The agent waits for the daemon and can sync once it sees
an external tool with readable credentials. Run only one watcher for the store.
To switch to a foreground watcher for troubleshooting, first unload the agent
with `launchctl bootout "gui/$(id -u)/dev.mjacobs.agy-reader"`.
