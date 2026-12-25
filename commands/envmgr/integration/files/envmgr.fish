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

@SETHOME@
@FISHCORE@function envmgr_prompt_info --description 'envmgr profile and config server'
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
