Output docs/showcase/media/dotfiles.gif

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
Type "S=$DEMO/dotfiles-src; mkdir -p $S/nvim && cd $S && git init -q && echo 'export EDITOR=nvim' > .zshrc && echo '-- init' > nvim/init.lua" Enter
Type `printf '{ "links": [ {"src": ".zshrc", "dest": "~/.zshrc"}, {"src": "nvim", "dest": "~/.config/nvim"} ] }' > .dotfiles.config.json` Enter
Type "git add -A && git -c user.name=d -c user.email=d@d commit -qm init && cd $HOME && echo 'old zshrc' > .zshrc && clear" Enter
Show

Type "envmgr dotfiles clone $DEMO/dotfiles-src" Enter
Sleep 1s
Type "envmgr dotfiles status" Enter
Sleep 1500ms
Type "envmgr dotfiles link" Enter
Sleep 1500ms
Type "ls -l ~/.zshrc ~/.config/nvim ~/.zshrc.envmgr-bak-*" Enter
Sleep 3s
