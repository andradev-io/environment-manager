Output docs/showcase/media/config-server.gif

Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 15
Set Width 1500
Set Height 480
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms

Hide
Type "source $SHOWCASE/setup.sh" Enter
Type "python3 $SHOWCASE/fake-config-server.py 5099 & SRV=$!; disown" Enter
Type "export ENVMGR_CONFIG_URL=http://127.0.0.1:5099" Enter
Type "clear" Enter
Sleep 1s
Show

Type "# the key lives in the OS keychain (or $ENVMGR_CONFIG_API_KEY), never in the profile" Enter
Type "export ENVMGR_CONFIG_API_KEY=cfs_demo_readonly" Enter
Type "envmgr profile add dev --from-config billing-service/dev" Enter
Sleep 1500ms
Type 'eval "$(envmgr use dev)"' Enter
Type "env | grep -E 'PAYMENTS|DB__|FEATURE'" Enter
Sleep 2s
Type 'eval "$(envmgr deactivate)"' Enter
Type "clear" Enter
Hide
Type "kill $SRV; sleep 0.5; clear" Enter
Show
Type "# server down? the last good response is cached" Enter
Type 'eval "$(envmgr use dev)"' Enter
Type "echo $DB__HOST" Enter
Sleep 3s
