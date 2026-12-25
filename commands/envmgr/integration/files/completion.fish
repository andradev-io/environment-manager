# envmgr completion (fish). fish loads this file at the first Tab on "envmgr",
# so envmgr is only started then, and the result matches the installed version.
if command -q envmgr
    set -l code (command envmgr completion fish 2>/dev/null | string collect)
    if string match -q '# fish completion for envmgr*' -- "$code"
        printf '%s\n' $code | source
    end
end
