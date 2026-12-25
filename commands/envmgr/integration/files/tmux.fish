# envmgr for tmux, fish part (printed by: envmgr integration print tmux --shell fish)
# Add to ~/.config/fish/config.fish. See "envmgr integration print tmux" for the rest.
#
# It runs tmux, once, only around a command: to clear the pane's value before the
# command and to set it again after. An empty Enter starts nothing.

@SETHOME@
@FISHCORE@if set -q TMUX; and set -q TMUX_PANE
    # __envmgr_tmux_shown is what the pane holds; unset means unknown.
    function __envmgr_tmux_prompt --on-event fish_prompt
        # The envmgr hook first, whichever of the two was added first.
        if functions -q __envmgr_hook
            __envmgr_hook
        end
        set -l profile
        set -l server
        set -l access
        __envmgr_prompt_read
        set -l text ''
        if test -n "$profile"
            set text "envmgr:$profile"
        end
        if test -n "$server"
            if test -n "$text"
                set text "$text "
            end
            set text "$text""cfg:$server"
            if test "$access" = write
                set text "$text!"
            end
        end
        if not set -q __envmgr_tmux_shown; or test "$__envmgr_tmux_shown" != "$text"
            if test -n "$text"
                command tmux set-option -p -t "$TMUX_PANE" @envmgr "$text" 2>/dev/null
            else
                command tmux set-option -p -u -t "$TMUX_PANE" @envmgr 2>/dev/null
            end
            set -g __envmgr_tmux_shown "$text"
        end
    end
    function __envmgr_tmux_preexec --on-event fish_preexec
        if not set -q __envmgr_tmux_shown; or test -n "$__envmgr_tmux_shown"
            command tmux set-option -p -u -t "$TMUX_PANE" @envmgr 2>/dev/null
        end
        set -e __envmgr_tmux_shown
    end
end
