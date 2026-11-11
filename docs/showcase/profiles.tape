Output docs/showcase/media/profiles.gif

Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 17
Set Width 1200
Set Height 480
Set Padding 20
Set Theme "Catppuccin Mocha"
Set TypingSpeed 45ms

Hide
Type "source $SHOWCASE/setup.sh && clear" Enter
Show

Type "# one variable, a value per environment" Enter
Type "envmgr set dev API_URL https://api.dev.example.com" Enter
Type "envmgr set local API_URL http://localhost:8080" Enter
Type "envmgr list" Enter
Sleep 1s
Type "clear" Enter

Type "# activate in THIS shell only" Enter
Type 'eval "$(envmgr use dev)"' Enter
Type 'echo $API_URL' Enter
Sleep 1s
Type 'eval "$(envmgr use local)"' Enter
Type 'echo $API_URL' Enter
Sleep 1s
Type 'eval "$(envmgr deactivate)"' Enter
Type 'echo "[${API_URL-unset}]"' Enter
Sleep 2s
