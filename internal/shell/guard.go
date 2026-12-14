package shell

import (
	"fmt"
	"path"
	"regexp"
	"strings"
)

// Tier is the three-tier command policy level: Allow runs without
// asking, Confirm requires user approval first, Deny never runs.
type Tier int

const (
	// TierAllow means the command matches no rule and may run.
	TierAllow Tier = iota
	// TierConfirm means the command is risky enough to require
	// explicit user approval before running.
	TierConfirm
	// TierDeny means the command must never run.
	TierDeny
)

// String returns the lowercase name of the tier.
func (t Tier) String() string {
	switch t {
	case TierAllow:
		return "allow"
	case TierConfirm:
		return "confirm"
	case TierDeny:
		return "deny"
	default:
		return "unknown"
	}
}

// Decision is the outcome of evaluating one command line against the
// policy. Rule names the matched rule (empty for TierAllow); Reason is
// a human-readable explanation.
type Decision struct {
	Tier   Tier
	Rule   string
	Reason string
}

// Rule identifiers reported in Decision.Rule.
const (
	ruleRmBroad       = "rm-broad"
	ruleMkfs          = "mkfs"
	ruleDdDevice      = "dd-device-target"
	rulePower         = "power"
	ruleInitRunlevel  = "init-runlevel"
	ruleForkBomb      = "fork-bomb"
	rulePipeShell     = "curl-pipe-to-shell"
	ruleCredentials   = "credentials"
	ruleSudo          = "sudo"
	ruleGitForcePush  = "git-force-push"
	ruleRecursivePerm = "recursive-chmod-chown"
	ruleDd            = "dd"
)

// Guard evaluates command lines against the three-tier policy. The
// zero value is ready to use; rules are structured (per-segment
// program + args, plus cross-segment pipeline checks), not raw
// substring matching on the whole line.
type Guard struct{}

// Decide parses line and evaluates the policy: deny rules first
// (per segment, then the cross-segment pipeline rule), then confirm
// rules, then allow. A malformed line (unbalanced quotes) returns an
// error and no decision.
func (g Guard) Decide(line string) (Decision, error) {
	// The fork bomb `:(){ :|:& };:` does not tokenize as a normal
	// command, so it is detected structurally on the raw line
	// before tokenization.
	if isForkBomb(line) {
		return Decision{
			Tier:   TierDeny,
			Rule:   ruleForkBomb,
			Reason: "fork bomb pattern (:(){ :|:& };:) detected",
		}, nil
	}

	segs, err := splitSegments(line)
	if err != nil {
		return Decision{}, err
	}
	parsed := make([][]string, 0, len(segs))
	for _, s := range segs {
		argv, err := tokenizeSegment(s.text)
		if err != nil {
			return Decision{}, err
		}
		parsed = append(parsed, argv)
	}

	// Deny rules win over confirm rules: check every segment for a
	// deny match first, then the pipeline rule.
	for _, argv := range parsed {
		if rule, reason, ok := matchDenySegment(argv); ok {
			return Decision{Tier: TierDeny, Rule: rule, Reason: reason}, nil
		}
	}
	if rule, reason, ok := matchPipeShell(segs, parsed); ok {
		return Decision{Tier: TierDeny, Rule: rule, Reason: reason}, nil
	}

	for _, argv := range parsed {
		if rule, reason, ok := matchConfirmSegment(argv); ok {
			return Decision{Tier: TierConfirm, Rule: rule, Reason: reason}, nil
		}
	}

	return Decision{
		Tier:   TierAllow,
		Reason: "no deny or confirm rule matched",
	}, nil
}

// forkBombPattern matches the canonical bash fork bomb `:(){ :|:& };:`
// and close variants: a function definition whose body pipes an
// invocation of the function itself into the background. This is a
// raw-line pattern check (the construct cannot be tokenized as a
// normal command); it may also match the pattern inside quotes, which
// errs on the safe side for a guard.
var forkBombPattern = regexp.MustCompile(`:\s*\(\s*\)\s*\{[^{}]*:[^{}]*\|[^{}]*&[^{}]*\}`)

// isForkBomb reports whether line has the structural shape of a fork
// bomb.
func isForkBomb(line string) bool {
	return forkBombPattern.MatchString(line)
}

// broadPaths are the rm targets denied when recursive+force is used.
// The tokenizer does not expand variables or tildes, so literal "$HOME"
// and "~" tokens are matched here as written.
var broadPaths = map[string]bool{
	"/":     true,
	"~":     true,
	"$HOME": true,
	"/home": true,
	"/usr":  true,
	"/etc":  true,
	"/var":  true,
	"/bin":  true,
	"/sbin": true,
	"/boot": true,
	".":     true,
	"*":     true,
}

// powerPrograms are the programs that always deny: they stop or
// restart the machine regardless of arguments.
var powerPrograms = map[string]bool{
	"shutdown": true,
	"reboot":   true,
	"halt":     true,
	"poweroff": true,
}

// credentialPattern describes one credential-path rule. At most one
// field is set per entry; every field is matched against each segment
// argument (the tokenizer keeps ~ and $HOME literal, so prefix
// matches work on the tokens as written).
type credentialPattern struct {
	desc   string
	prefix string // argument starts with this
	exact  string // argument equals this
	suffix string // argument ends with this
	base   string // basename of argument starts with this
}

func (p credentialPattern) matches(arg string) bool {
	switch {
	case p.prefix != "":
		return strings.HasPrefix(arg, p.prefix)
	case p.exact != "":
		return arg == p.exact
	case p.suffix != "":
		return strings.HasSuffix(arg, p.suffix)
	case p.base != "":
		return strings.HasPrefix(path.Base(arg), p.base)
	}
	return false
}

// credentialPatterns enumerates the credential paths denied on sight
// (AGENTS.md: "Never read, modify, or commit .env files, credentials,
// or secrets."). Any segment referencing one of these is denied
// regardless of program.
var credentialPatterns = []credentialPattern{
	{desc: "~/.ssh/", prefix: "~/.ssh/"},
	{desc: "~/.aws/", prefix: "~/.aws/"},
	{desc: "~/.gnupg/", prefix: "~/.gnupg/"},
	{desc: "~/.kube/config", exact: "~/.kube/config"},
	{desc: "~/.netrc", exact: "~/.netrc"},
	{desc: "/etc/shadow", exact: "/etc/shadow"},
	{desc: ".env", base: ".env"},
	{desc: "id_rsa", base: "id_rsa"},
	{desc: "*.pem", suffix: ".pem"},
}

// matchCredential reports whether arg references a credential path.
func matchCredential(arg string) (string, bool) {
	for _, p := range credentialPatterns {
		if p.matches(arg) {
			return p.desc, true
		}
	}
	return "", false
}

// matchDenySegment evaluates the per-segment deny rules for one
// segment's argv and returns the matched rule and reason.
func matchDenySegment(argv []string) (string, string, bool) {
	if len(argv) == 0 {
		return "", "", false
	}
	prog, args := argv[0], argv[1:]

	// rm recursive+force on a broad path.
	if prog == "rm" {
		if target, ok := rmBroadTarget(args); ok {
			return ruleRmBroad,
				fmt.Sprintf("rm -rf on broad path %q", target), true
		}
	}

	// mkfs and any mkfs.* variant.
	if prog == "mkfs" || strings.HasPrefix(prog, "mkfs.") {
		return ruleMkfs,
			fmt.Sprintf("%s formats a filesystem", prog), true
	}

	// dd writing to a device.
	if prog == "dd" {
		if target, ok := ddOfTarget(args); ok && strings.HasPrefix(target, "/dev/") {
			return ruleDdDevice,
				fmt.Sprintf("dd writes to device %q", target), true
		}
	}

	// Power programs, and init with runlevel 0 or 6.
	if powerPrograms[prog] {
		return rulePower,
			fmt.Sprintf("%s stops or restarts the machine", prog), true
	}
	if prog == "init" {
		for _, a := range args {
			if a == "0" || a == "6" {
				return ruleInitRunlevel,
					fmt.Sprintf("init runlevel %s", a), true
			}
		}
	}

	// Credential paths: any argument of any segment.
	for _, a := range args {
		if desc, ok := matchCredential(a); ok {
			return ruleCredentials,
				fmt.Sprintf("references credential path %s", desc), true
		}
	}

	return "", "", false
}

// rmBroadTarget reports whether rm args combine recursive and force
// flags with a broad path target. Flag parsing understands clustered
// short flags (-rf, -fr), long flags (--recursive, --force) and stops
// flag interpretation at --.
func rmBroadTarget(args []string) (string, bool) {
	// Pass 1: collect flags.
	recursive, force := false, false
	flagsDone := false
	for _, a := range args {
		if a == "--" {
			flagsDone = true
			continue
		}
		if flagsDone || !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		if strings.HasPrefix(a, "--") {
			switch a {
			case "--recursive":
				recursive = true
			case "--force":
				force = true
			}
			continue
		}
		for _, c := range a[1:] {
			switch c {
			case 'r', 'R':
				recursive = true
			case 'f', 'F':
				force = true
			}
		}
	}
	if !recursive || !force {
		return "", false
	}
	// Pass 2: look for a listed broad path among the operands.
	for _, a := range args {
		if a == "--" {
			continue
		}
		if broadPaths[a] {
			return a, true
		}
	}
	return "", false
}

// ddOfTarget returns the target of the first of= argument in dd args.
func ddOfTarget(args []string) (string, bool) {
	for _, a := range args {
		if rest, ok := strings.CutPrefix(a, "of="); ok {
			return rest, true
		}
	}
	return "", false
}

// pipeDownloadPrograms are the downloaders whose output piped into a
// shell interpreter is denied.
var pipeDownloadPrograms = map[string]bool{
	"curl": true,
	"wget": true,
}

// matchPipeShell evaluates the cross-segment deny rule: a curl or wget
// segment feeding a shell interpreter through a pipe.
func matchPipeShell(segs []splitSegment, parsed [][]string) (string, string, bool) {
	for i, argv := range parsed {
		if len(argv) == 0 || !pipeDownloadPrograms[argv[0]] {
			continue
		}
		if i+1 >= len(segs) {
			continue
		}
		next := parsed[i+1]
		if segs[i+1].op == "|" && len(next) > 0 && shellInterpreters[next[0]] {
			return rulePipeShell,
				fmt.Sprintf("%s piped into %s", argv[0], next[0]), true
		}
	}
	return "", "", false
}

// matchConfirmSegment evaluates the per-segment confirm rules for one
// segment's argv and returns the matched rule and reason.
func matchConfirmSegment(argv []string) (string, string, bool) {
	if len(argv) == 0 {
		return "", "", false
	}
	prog, args := argv[0], argv[1:]

	// sudo runs anything as root.
	if prog == "sudo" {
		return ruleSudo, "sudo requires root privileges", true
	}

	// git push with --force or -f rewrites remote history.
	if prog == "git" {
		hasPush, hasForce := false, false
		for _, a := range args {
			switch a {
			case "push":
				hasPush = true
			case "--force", "-f":
				hasForce = true
			}
		}
		if hasPush && hasForce {
			return ruleGitForcePush,
				"git push --force rewrites remote history", true
		}
	}

	// Recursive permission/ownership changes.
	if (prog == "chmod" || prog == "chown") && hasRecursiveFlag(args) {
		return ruleRecursivePerm,
			fmt.Sprintf("%s -R changes permissions recursively", prog), true
	}

	// Any other dd invocation (device targets already denied).
	if prog == "dd" {
		return ruleDd, "dd writes raw data", true
	}

	return "", "", false
}

// hasRecursiveFlag reports whether args contain a recursive flag: the
// long --recursive, or a short -R, including clustered with other short
// flags (-Rv, -vR are valid GNU chmod/chown clusters). Flag parsing
// stops at --, consistent with rmBroadTarget.
func hasRecursiveFlag(args []string) bool {
	flagsDone := false
	for _, a := range args {
		if a == "--" {
			flagsDone = true
			continue
		}
		if flagsDone || !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		if strings.HasPrefix(a, "--") {
			if a == "--recursive" {
				return true
			}
			continue
		}
		for _, c := range a[1:] {
			if c == 'R' {
				return true
			}
		}
	}
	return false
}
