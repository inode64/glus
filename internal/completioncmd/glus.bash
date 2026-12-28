# bash completion for glus: source <(glus completion bash)
_glus() {
    local line=${COMP_LINE:0:COMP_POINT} words
    read -ra words <<<"$line"
    [[ $line == *[[:space:]] ]] && words+=("")
    # Bash also splits words at "=", which --option=value holds, and replaces only the last part, $2: what comes before
    # it is taken off the candidates.
    local typed=${words[-1]}
    # Within quotes, $2 is all that they hold: a candidate would replace the words before the last one too.
    [[ $typed == *"$2" ]] || return
    mapfile -t COMPREPLY < <("$1" __complete "${words[@]:1}" 2>/dev/null)
    COMPREPLY=("${COMPREPLY[@]#"${typed%"$2"}"}")
}
complete -o default -F _glus glus
