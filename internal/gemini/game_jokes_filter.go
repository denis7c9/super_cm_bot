package gemini

import (
	"strings"
	"unicode"

	"github.com/denis1011101/super_cm_bot/internal/storage"
)

// gameJokeStyleExamples are the sample phrases shown to the model as a tone
// reference. They already exist in the game, so the model must never return
// them (or cosmetic variants of them): parseAndValidateGameJokes drops any line
// that matches one of these after normalization.
var gameJokeStyleExamples = []string{
	"это уже лучше чем единица 🤡",
	"на повышение идёшь? 🍆",
	"Это RAMPAGE, АУФ волчара 🐺🔥",
	"не переживай, до свадьбы отрастёт 🤥",
	"Чеееел... вообще ничего не сдвинулось.",
	"Вас перепутали в роддоме 👶",
	"Обмен без возврата 🤝",
	"А вот и наш волчара альфа самец! 🐺🔥",
	"Расследование завершено, голубчик попался! 🕵️‍♂️",
}

var gameJokeStyleExampleKeys = func() []string {
	keys := make([]string, 0, len(gameJokeStyleExamples))
	for _, example := range gameJokeStyleExamples {
		if key := normalizeGameJokeKey(example); key != "" {
			keys = append(keys, key)
		}
	}
	return keys
}()

// gameJokeThemeHints give each batch a few different optional angles, so
// separate requests do not converge on the same handful of images.
var gameJokeThemeHints = []string{
	"погода и зима", "кино и сериалы", "спорт и футбол", "еда и кухня",
	"транспорт и пробки", "космос", "работа и офис", "компьютерные игры",
	"животные", "школа и экзамены", "путешествия", "музыка",
	"рыбалка и дача", "супергерои", "строительство и ремонт", "магазины и скидки",
}

// Hard claims of growth and of loss. Stems are matched on the lower-cased text
// with "ё" folded to "е". They are deliberately short: the goal is to catch the
// obvious mood mismatch (a consolation under a gain, "it grew" under a loss),
// not to parse Russian.
var (
	gameJokeGainStems = []string{
		"вырос", "прирост", "подрос", "увелич", "удлин",
		"длиннее", "прибав", "наращ", "раздул",
	}
	gameJokeLossStems = []string{
		"отраст", "потеря", "потерь", "убыл", "убав", "уменьш",
		"сдул", "откат", "укоро", "сократ", "усох", "съежил",
	}
)

// normalizeGameJokeKey folds case, "ё", spacing, punctuation, emoji and
// stretched letters ("Чеееел" -> "чел"), so cosmetic edits of the same phrase
// compare equal.
func normalizeGameJokeKey(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	prevSpace := true
	var prev rune
	for _, r := range strings.ToLower(text) {
		if r == 'ё' {
			r = 'е'
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
				prev = 0
			}
			continue
		}
		if r == prev {
			continue
		}
		b.WriteRune(r)
		prev = r
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

// isGameJokeStyleCopy reports whether text repeats one of the prompt's style
// samples: the same phrase up to cosmetics, or a longer line containing it as
// whole words.
func isGameJokeStyleCopy(text string) bool {
	key := normalizeGameJokeKey(text)
	if key == "" {
		return false
	}
	padded := " " + key + " "
	for _, exampleKey := range gameJokeStyleExampleKeys {
		if key == exampleKey || strings.Contains(padded, " "+exampleKey+" ") {
			return true
		}
	}
	return false
}

// gameJokeContradictsCategory drops lines whose mood obviously clashes with the
// outcome of the category. Gains must not talk about losing or consolation,
// losses must not claim growth, and the neutral outcomes (zero, swap) claim
// neither. A future consolation ("до свадьбы вырастет") stays valid under a loss.
func gameJokeContradictsCategory(category, text string) bool {
	folded := strings.ReplaceAll(strings.ToLower(text), "ё", "е")
	switch category {
	case storage.GameJokePenAddSmall, storage.GameJokePenAddBig, storage.GameJokeGiga:
		return containsAnyStem(folded, gameJokeLossStems)
	case storage.GameJokePenDiffSmall, storage.GameJokePenDiffBig, storage.GameJokeUnh, storage.GameJokePenReset:
		return containsAnyStem(folded, gameJokeGainStems)
	case storage.GameJokePenZero, storage.GameJokePenSwap:
		return containsAnyStem(folded, gameJokeGainStems) || containsAnyStem(folded, gameJokeLossStems)
	default:
		return false
	}
}

func containsAnyStem(text string, stems []string) bool {
	for _, stem := range stems {
		if strings.Contains(text, stem) {
			return true
		}
	}
	return false
}

// dropSeenGameJokes returns the batch without the phrases whose normalized form
// is in seen. Categories that end up empty are removed.
func dropSeenGameJokes(jokes map[string][]string, seen map[string]struct{}) (map[string][]string, int) {
	if len(seen) == 0 {
		return jokes, 0
	}
	out := make(map[string][]string, len(jokes))
	dropped := 0
	for category, items := range jokes {
		kept := make([]string, 0, len(items))
		for _, item := range items {
			if _, dup := seen[normalizeGameJokeKey(item)]; dup {
				dropped++
				continue
			}
			kept = append(kept, item)
		}
		if len(kept) > 0 {
			out[category] = kept
		}
	}
	return out, dropped
}
