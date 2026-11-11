Output docs/showcase/media/tui.gif

Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 16
Set Width 1200
Set Height 700
Set Padding 16
Set Theme "Catppuccin Mocha"
Set TypingSpeed 45ms

Hide
Type "source $SHOWCASE/setup.sh && source $SHOWCASE/seed.sh && clear" Enter
Show

Type 'eval "$(envmgr tui --shell bash)"' Enter
Sleep 1500ms
Down
Sleep 700ms
Down
Sleep 700ms
Up
Sleep 500ms
Type "r"
Sleep 1200ms
Screenshot docs/showcase/media/tui.png
Type "r"
Sleep 400ms
Type "?"
Sleep 1500ms
Escape
Sleep 400ms
Down
Sleep 500ms
Up
Sleep 400ms
Up
Sleep 700ms
Enter
Sleep 700ms
Type "e"
Sleep 800ms
Type 'echo "$API_URL | $GCP_PROJECT"'
Enter
Sleep 2500ms
