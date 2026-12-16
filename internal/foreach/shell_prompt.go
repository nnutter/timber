package foreach

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const promptReadyPoll = 100 * time.Millisecond

const zshEnvironment = `
typeset -g _timber_prompt_dir=$ZDOTDIR
typeset -gi _timber_prompt_in _timber_prompt_out
exec {_timber_prompt_in}<&3 {_timber_prompt_out}>&4 3<&- 4>&-
if (( ${+TIMBER_FOREACH_ZDOTDIR} )); then
	ZDOTDIR=$TIMBER_FOREACH_ZDOTDIR
else
	unset ZDOTDIR
fi
unset TIMBER_FOREACH_ZDOTDIR
if [[ -r ${ZDOTDIR:-$HOME}/.zshenv ]]; then
	source "${ZDOTDIR:-$HOME}/.zshenv"
fi
typeset -g _timber_had_zdotdir=${+ZDOTDIR}
typeset -g _timber_user_zdotdir=${ZDOTDIR-}
ZDOTDIR=$_timber_prompt_dir
`

const zshPrompt = `
if (( _timber_had_zdotdir )); then
	ZDOTDIR=$_timber_user_zdotdir
else
	unset ZDOTDIR
fi
unset _timber_had_zdotdir _timber_user_zdotdir _timber_prompt_dir
if [[ -r ${ZDOTDIR:-$HOME}/.zshrc ]]; then
	source "${ZDOTDIR:-$HOME}/.zshrc"
fi

_timber_foreach_prompt_request() {
	local request
	if ! read -r -u "$1" request; then
		zle -F "$1"
		return
	fi
	case $request in
		q) [[ -z $BUFFER ]] && print -n -u "$_timber_prompt_out" y || print -n -u "$_timber_prompt_out" n ;;
		r) zle reset-prompt; print -n -u "$_timber_prompt_out" y ;;
	esac
}
zle -F "$_timber_prompt_in" _timber_foreach_prompt_request

typeset -g _timber_foreach_status_path=${TIMBER_FOREACH_STATUS_PATH-}
unset TIMBER_FOREACH_STATUS_PATH

_timber_foreach_status() {
	local state=$1 message=$2 details
	if [[ -n $_timber_foreach_status_path ]]; then
		printf '%s\n%s\n%s' timber "$state" "$message" > "${_timber_foreach_status_path}.shell.tmp" &&
			command mv -f -- "${_timber_foreach_status_path}.shell.tmp" "$_timber_foreach_status_path"
	else
		if [[ -n $message ]]; then
			details=$(printf '%s' "$message" | command base64)
		fi
		printf '\033]7501;id=timber:state=%s:app=timber:msg=%s\033\\' "$state" "$details"
	fi
}

_timber_foreach_preexec() {
	_timber_foreach_command_active=1
	_timber_foreach_status working ""
}

_timber_foreach_precmd() {
	local -i code=$?
	(( ${_timber_foreach_command_active:-0} )) || return 0
	_timber_foreach_command_active=0
	if (( code == 0 )); then
		_timber_foreach_status done ""
	else
		_timber_foreach_status error "exit status $code"
	fi
}

typeset -ga preexec_functions precmd_functions
preexec_functions=(_timber_foreach_preexec "${preexec_functions[@]}")
precmd_functions=(_timber_foreach_precmd "${precmd_functions[@]}")
`

type shellPrompt struct {
	request *os.File
	reply   *os.File
	active  bool
}

func (p *shellPrompt) close() {
	_ = p.request.Close()
	_ = p.reply.Close()
}

func (p *shellPrompt) query(request string, timeout time.Duration) bool {
	if !p.active {
		return false
	}
	deadline := time.Now().Add(timeout)
	if err := p.request.SetWriteDeadline(deadline); err != nil {
		return false
	}
	if err := p.reply.SetReadDeadline(deadline); err != nil {
		return false
	}
	if _, err := p.request.WriteString(request + "\n"); err != nil {
		p.active = false
		return false
	}
	var reply [1]byte
	if _, err := p.reply.Read(reply[:]); err != nil {
		p.active = false
		return false
	}
	return reply[0] == 'y'
}

// ready waits for the shell prompt to accept a request after startup. A slow
// shell startup can outlast one read deadline, so keep the same request
// pending until the shell answers, the context ends, or the pipe fails.
func (p *shellPrompt) ready(ctx context.Context) bool {
	if !p.active {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	if _, err := p.request.WriteString("q\n"); err != nil {
		p.active = false
		return false
	}
	var reply [1]byte
	for {
		if err := p.reply.SetReadDeadline(time.Now().Add(promptReadyPoll)); err != nil {
			p.active = false
			return false
		}
		_, err := p.reply.Read(reply[:])
		if err == nil {
			return reply[0] == 'y'
		}
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			p.active = false
			return false
		}
		if ctx.Err() != nil {
			return false
		}
	}
}

// startPromptShell wires a private control pipe into ZLE, leaving terminal input to the user.
func startPromptShell(shell *exec.Cmd, directory, statusPath string) (*shellPrompt, error) {
	paths := map[string]string{".zshenv": zshEnvironment, ".zshrc": zshPrompt}
	for name, script := range paths {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(script), 0o600); err != nil {
			return nil, err
		}
	}
	requestRead, requestWrite, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer func() { _ = requestRead.Close() }()
	replyRead, replyWrite, err := os.Pipe()
	if err != nil {
		return nil, errors.Join(err, requestWrite.Close())
	}
	defer func() { _ = replyWrite.Close() }()

	prompt := new(shellPrompt{request: requestWrite, reply: replyRead, active: true})
	shell.ExtraFiles = []*os.File{requestRead, replyWrite}
	shell.Env = append(os.Environ(), "ZDOTDIR="+directory, "TIMBER_FOREACH_STATUS_PATH="+statusPath)
	if original, ok := os.LookupEnv("ZDOTDIR"); ok {
		shell.Env = append(shell.Env, "TIMBER_FOREACH_ZDOTDIR="+original)
	}
	if err := shell.Start(); err != nil {
		prompt.close()
		return nil, fmt.Errorf("start interactive shell: %w", err)
	}
	return prompt, nil
}
