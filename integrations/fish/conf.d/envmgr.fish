# envmgr fish plugin (conf.d), installed by either:
#   fisher install andradev-io/environment-manager//integrations/fish
#   envmgr integration print fish > ~/.config/fish/conf.d/envmgr.fish
#
# Always: the function envmgr_prompt_info for your own prompt (it starts no
# program).
#
# Off unless set, in config.fish (set -g) or once with set -U:
#   set -g envmgr_rprompt yes   # show it after the right prompt
#   set -g envmgr_hook yes      # follow the selected profile
#   set -g envmgr_aliases yes   # em, emu (use), emd (deactivate)

status is-interactive; or exit

if test -d /System/Library
    set -g __envmgr_prompt_home "$HOME/Library/Application Support/envmgr"
else if test "$OS" = Windows_NT
    set -g __envmgr_prompt_home "$APPDATA/envmgr"
else if test -n "$XDG_CONFIG_HOME"
    set -g __envmgr_prompt_home "$XDG_CONFIG_HOME/envmgr"
else
    set -g __envmgr_prompt_home "$HOME/.config/envmgr"
end
function __envmgr_prompt_read --no-scope-shadowing
    set profile (string replace -ra '[^ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-]' '' -- "$ENVMGR_PROFILE")
    set server "$ENVMGR_CONFIG_SERVER"
    set access ''
    if test -z "$server"; and test -n "$ENVMGR_CONFIG_URL"
        set server env-url
    else if test -z "$server"
        set -l dir $__envmgr_prompt_home
        if test -n "$ENVMGR_HOME"
            set dir "$ENVMGR_HOME"
        end
        set -l file "$dir/config-server.current"
        if test -f "$file"; and test -r "$file"
            set -l line
            read -l line <"$file"
            set -l words (string split -n ' ' -- (string replace -ra '[\t\r]' ' ' -- "$line"))
            set server "$words[1]"
            set access "$words[2]"
        end
    end
    set server (string replace -ra '[^ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789._-]' '' -- "$server")
end
function __envmgr_prompt_segment
    set -l ret $status
    set -l profile
    set -l server
    set -l access
    __envmgr_prompt_read
    if test -n "$profile"
        printf 'envmgr:%s' $profile
    end
    if test -n "$server"
        if test -n "$profile"
            printf ' '
        end
        if test "$access" = write
            set_color red
            printf 'cfg:%s!' $server
            set_color normal
        else
            printf 'cfg:%s' $server
        end
    end
    return $ret
end
# A prompt cut short (Ctrl-C) must not silence the ones after it.
function __envmgr_prompt_reset --on-event fish_prompt
    set -e __envmgr_in_prompt
end
function __envmgr_prompt_status
    return $argv[1]
end
# Puts the segment after the right prompt that exists now. Each call keeps that
# prompt under a new name, so wrapping can never make a function call itself,
# and only the outermost wrapper prints.
function __envmgr_prompt_install
    if functions -q fish_right_prompt
        if string match -q -- '*__envmgr_prompt_segment*' (functions fish_right_prompt | string collect)
            return
        end
    end
    set -l orig ''
    if functions -q fish_right_prompt
        set -l n 1
        while functions -q __envmgr_right_$n
            set n (math $n + 1)
        end
        set orig __envmgr_right_$n
        functions -c fish_right_prompt $orig
        functions -e fish_right_prompt
    end
    function fish_right_prompt --inherit-variable orig
        set -l ret $status
        set -l outer 0
        if not set -q __envmgr_in_prompt
            set -g __envmgr_in_prompt
            set outer 1
        end
        set -l before
        if test -n "$orig"
            __envmgr_prompt_status $ret
            set before ($orig)
        end
        if test (count $before) -gt 0
            printf '%s' (string join \n -- $before | string collect)
        end
        if test $outer = 1
            set -e __envmgr_in_prompt
            set -l segment (__envmgr_prompt_segment | string collect)
            if test -n "$segment"
                if test (count $before) -gt 0
                    printf ' '
                end
                printf '%s' $segment
            end
        end
    end
end
function envmgr_prompt_info --description 'envmgr profile and config server'
    __envmgr_prompt_segment
end

# A program cannot change the shell that runs it, so its output is evaluated;
# anything that is not shell code (--help) is only printed.
function __envmgr_eval
    set -l code (command envmgr $argv --shell fish)
    or return
    if string match -q -r '^set -(gx|e) ' -- "$code[1]"
        printf '%s\n' $code | source
    else if test (count $code) -gt 0
        printf '%s\n' $code
    end
end

# Runs at the first prompt, after config.fish has set the options.
function __envmgr_plugin_start --on-event fish_prompt
    functions -e __envmgr_plugin_start
    if test "$envmgr_rprompt" = yes
        __envmgr_prompt_install
    end
    command -q envmgr; or return 0
    if test "$envmgr_hook" = yes
        # Only evaluated: nothing is written to your files.
        set -l code (command envmgr hook fish 2>/dev/null | string collect)
        if string match -q '# envmgr hook (fish)*' -- "$code"
            printf '%s\n' $code | source
            __envmgr_hook
        end
    end
    if test "$envmgr_aliases" = yes
        function em --wraps envmgr
            envmgr $argv
        end
        function emu
            __envmgr_eval use $argv
        end
        function emd
            __envmgr_eval deactivate $argv
        end
    end
end
