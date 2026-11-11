Output docs/showcase/media/hosts.gif

Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 16
Set Width 1200
Set Height 540
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms

Hide
Type "source $SHOWCASE/setup.sh" Enter
Type "printf '127.0.0.1 localhost\n10.1.1.1 my-nas\n' > $DEMO/hosts && export ENVMGR_HOSTS_FILE=$DEMO/hosts" Enter
Type "clear" Enter
Show

Type "# only the envmgr block is ever touched, with a backup first" Enter
Type "envmgr hosts add 10.0.0.5 api.dev.local --group dev --dry-run" Enter
Sleep 2s
Type "envmgr hosts add 10.0.0.5 api.dev.local --group dev" Enter
Type "envmgr hosts list" Enter
Sleep 1s
Type "cat $ENVMGR_HOSTS_FILE" Enter
Sleep 3s
