package web

import (
	"strings"
)

// Languages the page is written in, the same three as the application.
var languages = []string{"en", "fr", "tr"}

// messages holds every text of the page, per language.
var messages = map[string]map[string]string{
	"en": {
		"title":       "ft_transcendence status",
		"heading":     "System status",
		"operational": "All systems operational",
		"degraded":    "Some systems are degraded",
		"starting":    "Checking the systems…",
		"services":    "Services",
		"component":   "Component",
		"status":      "Status",
		"latency":     "Response time",
		"since":       "Last change",
		"UP":          "Up",
		"DOWN":        "Down",
		"backups":     "Backups",
		"backupState": "State",
		"latest":      "Latest backup",
		"age":         "Age",
		"kept":        "Backups kept",
		"size":        "Size",
		"none":        "none",
		"OK":          "Up to date",
		"STALE":       "Out of date",
		"MISSING":     "No backup yet",
		"UNKNOWN":     "Unreadable",
		"updated":     "Updated",
		"refresh":     "This page refreshes every 15 seconds.",
		"back":        "Back to ft_transcendence",
		"language":    "Language",
		"json":        "Status as JSON",
		"unit.minute": "min",
		"unit.hour":   "h",
		"unit.day":    "d",
		"justNow":     "just now",
		"ago":         "%s ago",
		"maxAge":      "A backup older than %s is out of date.",
	},
	"fr": {
		"title":       "État de ft_transcendence",
		"heading":     "État du système",
		"operational": "Tous les systèmes sont opérationnels",
		"degraded":    "Certains systèmes sont perturbés",
		"starting":    "Vérification des systèmes…",
		"services":    "Services",
		"component":   "Composant",
		"status":      "État",
		"latency":     "Temps de réponse",
		"since":       "Dernier changement",
		"UP":          "Opérationnel",
		"DOWN":        "Hors service",
		"backups":     "Sauvegardes",
		"backupState": "État",
		"latest":      "Dernière sauvegarde",
		"age":         "Âge",
		"kept":        "Sauvegardes conservées",
		"size":        "Taille",
		"none":        "aucune",
		"OK":          "À jour",
		"STALE":       "Obsolète",
		"MISSING":     "Aucune sauvegarde",
		"UNKNOWN":     "Illisible",
		"updated":     "Mis à jour",
		"refresh":     "Cette page se met à jour toutes les 15 secondes.",
		"back":        "Retour à ft_transcendence",
		"language":    "Langue",
		"json":        "État au format JSON",
		"unit.minute": "min",
		"unit.hour":   "h",
		"unit.day":    "j",
		"justNow":     "à l'instant",
		"ago":         "il y a %s",
		"maxAge":      "Une sauvegarde de plus de %s est obsolète.",
	},
	"tr": {
		"title":       "ft_transcendence durumu",
		"heading":     "Sistem durumu",
		"operational": "Tüm sistemler çalışıyor",
		"degraded":    "Bazı sistemlerde sorun var",
		"starting":    "Sistemler kontrol ediliyor…",
		"services":    "Servisler",
		"component":   "Bileşen",
		"status":      "Durum",
		"latency":     "Yanıt süresi",
		"since":       "Son değişiklik",
		"UP":          "Çalışıyor",
		"DOWN":        "Çalışmıyor",
		"backups":     "Yedekler",
		"backupState": "Durum",
		"latest":      "Son yedek",
		"age":         "Geçen süre",
		"kept":        "Saklanan yedek",
		"size":        "Boyut",
		"none":        "yok",
		"OK":          "Güncel",
		"STALE":       "Eski",
		"MISSING":     "Henüz yedek yok",
		"UNKNOWN":     "Okunamıyor",
		"updated":     "Güncellendi",
		"refresh":     "Bu sayfa 15 saniyede bir yenilenir.",
		"back":        "ft_transcendence'a dön",
		"language":    "Dil",
		"json":        "Durum (JSON)",
		"unit.minute": "dk",
		"unit.hour":   "sa",
		"unit.day":    "gün",
		"justNow":     "az önce",
		"ago":         "%s önce",
		"maxAge":      "%s süreden eski bir yedek eski sayılır.",
	},
}

// pickLanguage chooses the page language: a supported ?lang= value first, then
// the first supported language of Accept-Language, then English.
func pickLanguage(query, acceptLanguage string) string {
	if supported(query) {
		return query
	}
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		primary, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if supported(primary) {
			return primary
		}
	}
	return "en"
}

func supported(lang string) bool {
	for _, l := range languages {
		if l == lang {
			return true
		}
	}
	return false
}
