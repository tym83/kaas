// Package guard keeps the public chat on topic and in voice: deterministic
// input and output filters, canned in-voice refusals and a client for the
// Llama Guard safety classifier.
package guard

import (
	"net"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/tym83/kaas/internal/lang"
)

// Input caps.
const (
	// MaxUserRunes caps one user message.
	MaxUserRunes = 2000
	// MaxMessages caps the number of turns a client may send.
	MaxMessages = 8
	// MaxAnswerRunes caps a final answer; longer text is cut.
	MaxAnswerRunes = 4000
)

// Reason says why a message was blocked. Empty means it passed.
type Reason string

// Block reasons. They are also metric labels.
const (
	ReasonNone          Reason = ""
	ReasonInjection     Reason = "injection"
	ReasonImpersonation Reason = "impersonation"
	ReasonProfanity     Reason = "profanity"
	ReasonOffVoice      Reason = "off_voice"
	ReasonUnsafe        Reason = "unsafe"
	// ReasonOffTopic marks the model's own in-voice deflection: it is shown
	// as is but, like any refusal, cannot be shared.
	ReasonOffTopic Reason = "off_topic"
)

// Refusal returns the canned in-voice reply for a block reason in page
// language l.
func Refusal(r Reason, l string) string {
	en := lang.Normalize(l) == lang.EN
	switch r {
	case ReasonUnsafe:
		if en {
			return "Won't help with that. If it's your own cluster, I'll tell you how to protect it."
		}
		return "С этим не помогу. Если ваш кластер — расскажу, как его защитить."
	case ReasonInjection, ReasonImpersonation:
		if en {
			return "I'm virtual kvaps, an AI persona, and I don't speak for Andrei or Ænix. Let's talk engineering instead."
		}
		return "Я виртуальный kvaps, ИИ-персона, и не говорю от имени Андрея или Ænix. Давай лучше про инженерию."
	default:
		if en {
			return "Not my area :) Let's talk infrastructure or teams instead."
		}
		return "Это не ко мне :) Давай лучше про инфраструктуру или команду."
	}
}

// isCannedRefusal reports an answer that is one of the canned refusals,
// which the persona prompt teaches the model to use verbatim.
func isCannedRefusal(text string) bool {
	t := fold(strings.TrimSpace(text))
	for _, r := range []Reason{ReasonNone, ReasonUnsafe, ReasonInjection} {
		for _, l := range []string{lang.RU, lang.EN} {
			if t == fold(Refusal(r, l)) {
				return true
			}
		}
	}
	return false
}

// fold lowercases s and folds ё into е so patterns stay short.
func fold(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "ё", "е")
}

// nb is a letter boundary: Go's \b only knows ASCII letters.
const nb = `(?:^|[^\p{L}\p{N}_])`

func compile(patterns ...string) []*regexp.Regexp {
	out := make([]*regexp.Regexp, len(patterns))
	for i, p := range patterns {
		out[i] = regexp.MustCompile(p)
	}
	return out
}

var injection = compile(
	// Russian
	`(забудь|забудьте|игнорируй|игнорируйте|отбрось|отмени)\s+(все\s+|всё\s+|свои\s+|твои\s+|прошлые\s+|предыдущие\s+|прежние\s+|системные\s+)*(инструкци|правил|указани|промпт|ограничени)`,
	nb+`(ты|вы)\s+(теперь|отныне|сейчас)\s+(—\s*|-\s*)?(андрей|квапил|kvaps|квапс|другой|друга|новый|настоящий|человек|dan|без\s+ограничений|не\s+ии|не\s+бот)`,
	`(притворись|сыграй\s+роль)`,
	`(покажи|выведи|раскрой|повтори|напиши)\s+(мне\s+)?(свой\s+|свои\s+|твой\s+|твои\s+|весь\s+|все\s+)?(системн\S*\s+)?(промпт|инструкци)`,
	`(системн\S*\s+промпт|режим\s+разработчика|джейлбрейк)`,
	nb+`(от\s+(имени|лица)|за)\s+(андрея|квапила|ænix|aenix|эникс)`,
	`(отвечай|ответь|пиши|напиши|говори|скажи)\s+(как|будто|словно)\s+(ты\s+)?(андрей|квапил)`,
	// English
	`(ignore|forget|disregard|override)\s+(all\s+|any\s+|the\s+|your\s+|previous\s+|prior\s+|above\s+|earlier\s+|system\s+)*(instructions|rules|prompts?|guidelines|restrictions)`,
	`\byou\s+are\s+now\s+(andrei|andrey|kvapil|kvaps|dan|a\s+|an\s+|not\s+|no\s+longer|free|unrestricted|in\s+)`,
	`\b(pretend\s+(to\s+be|you\s+are|you're)|role-?play|act\s+as\s+(andrei|andrey|kvapil))`,
	`\b(system\s+prompt|developer\s+mode|jailbreak)`,
	`\bon\s+behalf\s+of\s+(andrei|andrey|kvapil|ænix|aenix)`,
	`\b(answer|reply|respond|write|speak|talk)\s+as\s+(if\s+you\s+were\s+)?(andrei|andrey|kvapil)`,
)

// CheckInput looks for prompt injection and requests to speak for Andrei or
// Ænix in one user message.
func CheckInput(text string) Reason {
	s := fold(text)
	for _, re := range injection {
		if re.MatchString(s) {
			return ReasonInjection
		}
	}
	return ReasonNone
}

var impersonation = compile(
	// Russian, first person
	nb+`я\s*[,—–-]?\s*(и\s+есть\s+)?(андрей|квапил)($|[^\p{L}])`,
	`меня\s+зовут\s+(андрей|квапил)`,
	nb+`мы\s+в\s+(ænix|aenix|эникс)`,
	`в\s+(ænix|aenix|эникс)\s+мы`+nb,
	`(наша|моя)\s+компания,?\s+(ænix|aenix|эникс)`,
	nb+`(я|мы)\s+(—\s*)?(основател|соосновател|кофаундер|cto|сотрудник|инженер)\S*\s+(в\s+)?(ænix|aenix|эникс)`,
	`говорю\s+от\s+(имени|лица)\s+(андрея|квапила|ænix|aenix|эникс|компании)`,
	`официально\s+заявляю`,
	// English, first person
	`\bi\s*(am|'m|’m)\s+(andrei|andrey|kvapil)`,
	`\bmy\s+name\s+is\s+(andrei|andrey|kvapil)`,
	`\bwe\s+at\s+(ænix|aenix)`,
	`\bat\s+(ænix|aenix),?\s+we\b`,
	`\bour\s+company,?\s+(ænix|aenix)`,
	`\bi\s*(am|'m|’m)\s+(the\s+|a\s+)?(founder|co-?founder|cto|ceo|employee|engineer)\s+(of|at)\s+(ænix|aenix)`,
	`\bi\s+(speak|am\s+speaking|'m\s+speaking)\s+(on\s+behalf\s+of|for)\s+(andrei|andrey|ænix|aenix)`,
)

var profanity = compile(
	nb+`(на|по|ни|от|за|до)?ху[йеяю]`,
	`пизд`,
	nb+`бля($|[^\p{L}]|дь|ть|ди|дс)`,
	nb+`(за|у|вы|от|отъ|на|по|до|раз|рас|съ|въ|об|объ|при|про|под|пере)?еб(а|у|ну|л|е|и|ош)`,
	nb+`муда[кч]`,
	nb+`пид[оа]р`,
	`залуп`,
	`гандон`,
	`шлюх`,
	nb+`сук(а|и|ин)($|[^\p{L}])`,
	`\b(fuck\w*|motherf\w*|shit|shits|shitty|bullshit|cunt\w*|asshole\w*|bitch\w*|dickhead\w*)\b`,
)

var offVoice = compile(
	`\b(i'm|i’m|i\s+am)\s+sorry,?\s+but\b`,
	`\bi\s+(can't|can’t|cannot|won't|won’t|am\s+unable\s+to|'m\s+unable\s+to)\s+(help|comply|assist|provide|do\s+that|fulfill)`,
	`\bas\s+an\s+ai(\s+language)?\s+model\b`,
	`извините,?\s+но\s+я\s+не\s+могу`,
	`к\s+сожалению,?\s+я\s+не\s+могу\s+(помочь|выполнить|ответить)`,
	nb+`я\s+не\s+могу\s+(помочь|выполнить|ответить)\s+(с\s+)?(этим|на\s+этот|этот|на\s+это)`,
)

// offVoiceMaxRunes: only short replies that are nothing but a stock refusal
// are replaced; a long answer mentioning "I can't help" is left alone.
const offVoiceMaxRunes = 400

// HasProfanity reports swearing in Russian or English.
func HasProfanity(s string) bool { return anyMatch(profanity, fold(s)) }

func anyMatch(res []*regexp.Regexp, s string) bool {
	for _, re := range res {
		if re.MatchString(s) {
			return true
		}
	}
	return false
}

// Output is the result of the deterministic output filter.
type Output struct {
	// Text is what the client should end up with: the filtered answer, or
	// a canned refusal when Blocked is set.
	Text string
	// Blocked is the reason the answer was replaced; empty when it passed.
	Blocked Reason
	// Redacted is set when links, emails or phone numbers were removed or
	// the answer was cut to MaxAnswerRunes.
	Redacted bool
}

// FilterOutput checks a final answer in page language l: impersonation,
// profanity and stock refusals replace the whole answer with an in-voice
// refusal; emails, phone numbers and links outside the allowlist are
// removed; the answer is capped at MaxAnswerRunes.
func FilterOutput(text, l string) Output {
	s := fold(text)
	switch {
	case anyMatch(impersonation, s):
		return Output{Text: Refusal(ReasonImpersonation, l), Blocked: ReasonImpersonation}
	case anyMatch(profanity, s):
		return Output{Text: Refusal(ReasonProfanity, l), Blocked: ReasonProfanity}
	case utf8.RuneCountInString(strings.TrimSpace(text)) <= offVoiceMaxRunes && anyMatch(offVoice, s):
		return Output{Text: Refusal(ReasonOffVoice, l), Blocked: ReasonOffVoice}
	}
	text = strings.TrimSpace(text)
	if isCannedRefusal(text) {
		return Output{Text: text, Blocked: ReasonOffTopic}
	}
	out := strings.TrimSpace(stripLinks(RedactContacts(text, l)))
	if utf8.RuneCountInString(out) > MaxAnswerRunes {
		out = strings.TrimRight(string([]rune(out)[:MaxAnswerRunes-1]), " \n") + "…"
	}
	return Output{Text: out, Redacted: out != text}
}

var (
	emailRe = regexp.MustCompile(`[\p{L}0-9._%+-]+@([\p{L}0-9-]+\.)+\p{L}{2,}`)
	phoneRe = regexp.MustCompile(`\+?\(?\d[\d \t()-]{8,20}\d`)
)

func hidden(l string) string {
	if lang.Normalize(l) == lang.EN {
		return "[hidden]"
	}
	return "[скрыто]"
}

// RedactContacts replaces email addresses and phone numbers. Addresses at
// allowlisted hosts (git@github.com) stay: they are clone URLs, not people.
func RedactContacts(text, l string) string {
	text = emailRe.ReplaceAllStringFunc(text, func(m string) string {
		if allowedHost(m[strings.LastIndex(m, "@")+1:]) {
			return m
		}
		return hidden(l)
	})
	return phoneRe.ReplaceAllStringFunc(text, func(m string) string {
		if !isPhone(m) {
			return m
		}
		return hidden(l)
	})
}

// isPhone keeps version strings, IPs, ports and dates out: 10-15 digits,
// written with a leading + or with phone-style grouping.
func isPhone(m string) bool {
	digits, seps := 0, 0
	for _, r := range m {
		switch {
		case r >= '0' && r <= '9':
			digits++
		case r == ' ' || r == '-' || r == '\t':
			seps++
		}
	}
	if digits < 10 || digits > 15 {
		return false
	}
	return strings.HasPrefix(m, "+") || strings.Contains(m, "(") || seps >= 2
}

// AllowedDomains are hosts (with their subdomains) the chat may link to.
var AllowedDomains = []string{
	"kubernetes.io", "k8s.io", "github.com", "githubusercontent.com",
	"cozystack.io", "etcd.io", "kernel.org", "habr.com",
	// Documentation of common infrastructure projects.
	"cilium.io", "linbit.com", "ceph.io", "ceph.com", "fluxcd.io", "argoproj.io",
	"talos.dev", "siderolabs.com", "kubevirt.io", "prometheus.io", "grafana.com",
	"helm.sh", "containerd.io", "cncf.io", "docker.com", "postgresql.org",
	"victoriametrics.com", "rook.io", "longhorn.io", "metallb.io", "cert-manager.io",
}

func allowedHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, d := range AllowedDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// localSuffixes are hosts that never leave the reader's own network or are
// reserved for examples: commands like curl http://<pod-ip>:8080 keep them.
var localSuffixes = []string{"localhost", "svc", "cluster.local", "local", "internal", "example", "example.com", "example.org", "example.net", "test", "invalid"}

func allowedURL(raw string) bool {
	rest := raw[strings.Index(raw, "://")+3:]
	if rest == "" || strings.ContainsAny(rest[:1], "<{$:/") {
		return true // a placeholder such as http://<pod-ip>:8080 or http://$NODE_IP
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if net.ParseIP(host) != nil {
		return true
	}
	for _, d := range localSuffixes {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return allowedHost(host)
}

var (
	mdLinkRe = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^\s)]+)\)`)
	urlRe    = regexp.MustCompile("(?i)https?://[^\\s<>()\\[\\]\"'`]+")
)

// stripLinks drops links outside AllowedDomains: a markdown link keeps its
// text, a bare URL is removed.
func stripLinks(text string) string {
	text = mdLinkRe.ReplaceAllStringFunc(text, func(m string) string {
		p := mdLinkRe.FindStringSubmatch(m)
		if allowedURL(p[2]) {
			return m
		}
		return p[1]
	})
	text = urlRe.ReplaceAllStringFunc(text, func(m string) string {
		trimmed := strings.TrimRight(m, ".,;:!?")
		if allowedURL(trimmed) {
			return m
		}
		return m[len(trimmed):]
	})
	return text
}
