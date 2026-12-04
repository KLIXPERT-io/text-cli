package compliance

// The Heilmittelwerbegesetz policy: § 3 (irreführende Werbung) and § 11
// (Werbeverbote außerhalb der Fachkreise), as published at
// https://www.gesetze-im-internet.de/heilmwerbg/.
//
// What is in and what is out, and why:
//
//   - § 3 applies to every audience. Every number of Satz 2 has a check; the
//     list is "insbesondere", so the model is also what catches a misleading
//     claim no number names.
//   - § 11 applies only outside the Fachkreise. The policy assumes the text
//     addresses the public — a practice's website does — and says so in its
//     context rather than asking for a flag.
//   - § 11 Abs. 1 Satz 1 Nr. 5 (bildliche Darstellungen) and the pictures of
//     Satz 3 Nr. 1 are about images, which a text check cannot see. The
//     before/after check flags the text that announces such pictures.
//   - § 11 Abs. 1 Satz 1 Nr. 8 (Werbevorträge mit Feilbieten) is an event,
//     not a wording, and has no check.
//   - Several provisions share one check where they ask the same question of
//     the same text: § 3 Nr. 2 c and § 11 Nr. 9 (Werbezweck nicht erkennbar),
//     § 11 Nr. 12 and Satz 3 Nr. 2 (Kinder), § 11 Nr. 14 and 15 (Proben).
//     Asking a model the same question twice buys nothing but a second bill.
//
// The patterns are the wording that guides and Abmahnungen keep naming. They
// are a floor, not a definition: their risk is a guess at how often that
// wording is a real problem, and the model's answer overrides it in context.
//
// Messages and suggestions are German, because they are what a German
// reviewer reads and the provisions are named in German; the questions are
// English instructions to a model.

// adj matches a German adjective ending, so one pattern covers "unbedenklich",
// "unbedenkliche", "unbedenklicher" and the rest.
const adj = `(?:e|er|es|en|em)?`

func init() {
	Register(Policy{
		Name:        "hwg",
		Title:       "Heilmittelwerbegesetz (§§ 3, 11 HWG)",
		Description: "Irreführende Heilmittelwerbung (§ 3) und Werbeverbote außerhalb der Fachkreise (§ 11): Wirk- und Erfolgsversprechen, verharmloste Risiken, getarnte Werbung, Qualifikationsangaben, Empfehlungen, Patientenstimmen, Vorher-Nachher, Gewinnspiele, Proben und Vergleiche.",
		Languages:   []string{"de"},
		// Short on purpose: it precedes every question, and a decision model
		// bills the input once per question.
		Context: "German health advertising for the general public (a doctor's, clinic's or health product's web page)",
		Checks:  hwgChecks,
	})
}

var hwgChecks = []Check{
	{
		ID:    "hwg-3-1",
		Law:   "§ 3 Satz 2 Nr. 1 HWG",
		Title: "Wirkaussage ohne Beleg",
		Scope: ScopeSentence,
		Question: "Does the sentence make an absolute, exaggerated or unqualified promise of a therapeutic or health effect — for example that " +
			"a treatment heals or cures, removes the cause of a disease, restores health or sight completely, strengthens the immune system or " +
			"detoxifies, or that its effect is clinically or scientifically proven? A sober description of what a treatment is used for or how it " +
			"works, or a qualified statement ('can help', 'many patients'), is not such a promise.",
		Message: "Wirkaussage: Eine therapeutische Wirkung darf nur behauptet werden, wenn sie gesicherter wissenschaftlicher Erkenntnis entspricht. " +
			"Fehlt der Beleg, ist die Werbung irreführend.",
		Suggestion: "Beleg prüfen (Studie, Zulassung, Leitlinie) oder zurückhaltend formulieren: „kann … lindern“, „wird eingesetzt bei …“.",
		Patterns: []Pattern{
			{Expr: `heil(?:t|en|te|ten)`, Risk: RiskMedium},
			{Expr: `Heilung`, Risk: RiskLow},
			{Expr: `(?:beseitigt|bekämpft|stoppt|besiegt|eliminiert)\s+(?:die\s+|alle\s+)?(?:Ursachen?|Krankheit(?:en)?|Schmerzen|Beschwerden|Entzündung(?:en)?|Migräne|Arthrose|Rheuma|Tinnitus|Krebs|Cellulite)`, Risk: RiskMedium},
			{Expr: `(?:klinisch|wissenschaftlich|medizinisch|ärztlich)\s+(?:bewiesen|belegt|bestätigt|erwiesen|nachgewiesen)` + adj, Risk: RiskMedium},
			{Expr: `(?:klinisch|dermatologisch|wissenschaftlich)\s+(?:getestet|geprüft)` + adj, Risk: RiskLow},
			{Expr: `nachweislich`, Risk: RiskLow},
			{Expr: `(?:wirkt|wirken|hilft|helfen)\s+(?:sofort|nachhaltig|zuverlässig|effektiv|gegen)`, Risk: RiskMedium},
			{Expr: `hilft\s+bei`, Risk: RiskLow},
			{Expr: `(?:stärkt|stärken|aktiviert|aktivieren)\s+(?:das\s+|Ihr\s+)?(?:Immunsystem|Abwehrkräfte|Selbstheilungskräfte)`, Risk: RiskMedium},
			{Expr: `(?:entgiftet|entgiften|entschlackt|entschlacken|Entgiftung|Entschlackung)`, Risk: RiskMedium},
		},
	},
	{
		ID:    "hwg-3-2a",
		Law:   "§ 3 Satz 2 Nr. 2 Buchst. a HWG",
		Title: "Erfolgsversprechen",
		Scope: ScopeSentence,
		Question: "Does the sentence promise or strongly suggest that a treatment, medicine or product will certainly succeed — " +
			"a guarantee of success, '100 %', 'always works', 'in every case', 'never again', or permanent or definitive results?",
		Message: "Erfolgsversprechen: Der Eindruck, ein Erfolg sei mit Sicherheit zu erwarten, ist irreführend — " +
			"ein sicherer Behandlungserfolg lässt sich in der Medizin praktisch nie belegen.",
		Suggestion: "Garantie- und Absolutformulierungen streichen („garantiert“, „immer“, „100 %“, „dauerhaft“) und Ergebnisse als möglich, nicht als sicher beschreiben.",
		Patterns: []Pattern{
			{Expr: `\p{L}*erfolgsgarantie`, Risk: RiskHigh},
			{Expr: `garantiert` + adj + `\s+(?:Erfolg|Wirkung|Ergebnis(?:se)?|wirksam|schmerzfrei|dauerhaft|beschwerdefrei|faltenfrei)`, Risk: RiskHigh},
			{Expr: `(?:Erfolg|Wirkung|Ergebnis|Heilung)\s+(?:ist\s+)?garantiert`, Risk: RiskHigh},
			{Expr: `garantier(?:t|te|ten|en)` + adj, Risk: RiskMedium},
			{Expr: `\p{L}*garantie`, Risk: RiskMedium},
			{Expr: `(?:hilft|wirkt|funktioniert|wirken|helfen)\s+(?:immer|bei\s+jedem|in\s+jedem\s+Fall)`, Risk: RiskHigh},
			{Expr: `100\s*(?:%|Prozent)\s+(?:Erfolg|erfolgreich|wirksam|Wirkung|zufrieden|sicher|beschwerdefrei|schmerzfrei)`, Risk: RiskHigh},
			{Expr: `(?:sicher` + adj + `\s+Erfolg|Erfolg\s+mit\s+Sicherheit|Erfolgsquote\s+von\s+100)`, Risk: RiskHigh},
			{Expr: `in\s+jedem\s+Fall`, Risk: RiskMedium},
			{Expr: `nie\s+wieder`, Risk: RiskMedium},
			{Expr: `(?:dauerhaft|endgültig|für\s+immer)\s+(?:schmerzfrei|beschwerdefrei|weg|verschwunden|geheilt|beseitigt|befreit|vorbei)`, Risk: RiskMedium},
			{Expr: `für\s+immer`, Risk: RiskLow},
		},
	},
	{
		ID:    "hwg-3-2b",
		Law:   "§ 3 Satz 2 Nr. 2 Buchst. b HWG",
		Title: "Risiken verharmlost",
		Scope: ScopeSentence,
		Question: "Does the sentence claim or suggest that a treatment, medicine or product has no side effects, no risks or no harmful effects, " +
			"or that it is completely safe, harmless or painless?",
		Message: "Verharmlosung: Der Eindruck, bei bestimmungsgemäßem oder längerem Gebrauch träten keine schädlichen Wirkungen auf, " +
			"ist irreführend, wenn er nicht uneingeschränkt zutrifft.",
		Suggestion: "Absolute Sicherheitsaussagen streichen („ohne Nebenwirkungen“, „völlig unbedenklich“, „risikolos“) und auf die Aufklärung über Risiken im Gespräch verweisen.",
		Patterns: []Pattern{
			{Expr: `ohne\s+(?:jegliche\s+|jede\s+|irgendwelche\s+)?Nebenwirkungen?`, Risk: RiskHigh},
			{Expr: `nebenwirkungsfrei` + adj, Risk: RiskHigh},
			{Expr: `frei\s+von\s+Nebenwirkungen`, Risk: RiskHigh},
			{Expr: `keine(?:rlei)?\s+(?:Nebenwirkungen|Risiken)`, Risk: RiskHigh},
			{Expr: `ohne\s+(?:jedes\s+|jegliches\s+)?(?:Risiko|Risiken)`, Risk: RiskHigh},
			{Expr: `risiko(?:los|frei)` + adj, Risk: RiskHigh},
			{Expr: `(?:völlig|absolut|vollkommen|komplett|garantiert|100\s*(?:%|Prozent))\s+(?:unbedenklich|harmlos|ungefährlich|risikolos|sicher|schmerzfrei|nebenwirkungsfrei|verträglich)` + adj, Risk: RiskHigh},
			{Expr: `(?:unbedenklich|ungefährlich|bedenkenlos)` + adj, Risk: RiskMedium},
			{Expr: `schmerzfrei` + adj, Risk: RiskMedium},
		},
	},
	{
		ID:    "hwg-3-2c",
		Law:   "§ 3 Satz 2 Nr. 2 Buchst. c, § 11 Abs. 1 Satz 1 Nr. 9 HWG",
		Title: "Werbung als Information getarnt",
		Scope: ScopeDocument,
		Question: "Is this text presented as neutral, independent or editorial information — such as an independent guide, test, comparison " +
			"or news article — while it actually promotes a specific practice, treatment, medicine or product, so that its advertising purpose " +
			"or its sender is not clearly recognisable?",
		Message: "Getarnte Werbung: Der Text wirkt wie neutrale Information (Ratgeber, Test, Bericht), dient aber der Werbung. " +
			"Werbezweck und Absender müssen klar erkennbar sein.",
		Suggestion: "Absender und Werbecharakter deutlich machen (Praxisname, ggf. „Anzeige“); „unabhängig“ oder „neutral“ nur, wenn es zutrifft.",
		Patterns: []Pattern{
			{Expr: `(?:unabhängig|neutral|objektiv)` + adj + `\s+(?:Ratgeber|Test|Testbericht|Bericht|Information(?:en)?|Vergleich|Experten|Redaktion|Beratung|Aufklärung)`, Risk: RiskMedium},
			{Expr: `keine\s+(?:Werbung|bezahlte\s+Anzeige)`, Risk: RiskMedium},
		},
	},
	{
		ID:    "hwg-3-3a",
		Law:   "§ 3 Satz 2 Nr. 3 Buchst. a HWG",
		Title: "Angaben zu Zusammensetzung oder Verfahren",
		Scope: ScopeSentence,
		Question: "Does the sentence make a promotional or absolute claim about the composition or nature of a product, or about how gentle, " +
			"natural, safe or new a procedure is — for example 'purely herbal', '100 % natural', 'chemical-free', 'without surgery', 'scar-free', " +
			"'completely gentle', or 'the most modern', 'unique' or 'revolutionary' method? A neutral description of how a procedure is carried " +
			"out, or which device it uses, is not such a claim.",
		Message: "Beschaffenheits- oder Verfahrensangabe: Aussagen über die Zusammensetzung eines Mittels oder die Art eines Verfahrens " +
			"müssen wahr sein und dürfen nicht täuschen.",
		Suggestion: "Mit Inhaltsstoffliste, Gebrauchsinformation oder Methodenbeschreibung abgleichen; Superlative („modernste“, „einzigartig“) nur mit Beleg.",
		Patterns: []Pattern{
			{Expr: `rein\s+pflanzlich` + adj, Risk: RiskLow},
			{Expr: `(?:100\s*(?:%|Prozent)|rein|ganz|völlig|komplett)\s+natürlich` + adj, Risk: RiskLow},
			{Expr: `(?:ohne\s+Chemie|chemiefrei` + adj + `|frei\s+von\s+(?:Chemie|Schadstoffen|Giftstoffen))`, Risk: RiskMedium},
			{Expr: `ohne\s+(?:Skalpell|OP|Operation|Narben|Schnitte?)`, Risk: RiskMedium},
			{Expr: `narbenfrei` + adj, Risk: RiskMedium},
			{Expr: `(?:modernst|neuest|innovativst|fortschrittlichst)(?:e|er|es|en|em)\s+(?:Methoden?|Verfahren|Techniken|Technik|Technologien?|Behandlung(?:en)?|Therapien?|Geräte?)`, Risk: RiskMedium},
			{Expr: `(?:revolutionär|bahnbrechend|einzigartig|weltweit\s+einzig)` + adj, Risk: RiskMedium},
		},
	},
	{
		ID:    "hwg-3-3b",
		Law:   "§ 3 Satz 2 Nr. 3 Buchst. b HWG",
		Title: "Angaben zu Person, Qualifikation oder Erfolgen",
		Scope: ScopeSentence,
		Question: "Does the sentence make an emphatic or checkable claim about the qualifications, titles, specialisation, rank, reputation or " +
			"track record of the doctor, practice, clinic, manufacturer or staff — for example 'specialist', 'leading', 'Germany's best', " +
			"'number 1', a professor title, case numbers like '55,000 successful operations', or 'absolutely competent hands'? Plainly naming " +
			"the team, or calling its doctors experienced, is not such a claim.",
		Message: "Qualifikations- oder Erfolgsangabe: Angaben zu Titeln, Spezialisierung, Rang oder Behandlungszahlen müssen wahr und belegbar sein; " +
			"Bezeichnungen wie „Spezialist“ oder „führend“ sind zudem berufsrechtlich heikel.",
		Suggestion: "Nur nachweisbare Qualifikationen nennen (Facharzttitel, Zusatzbezeichnungen, belegbare Fallzahlen); Rang- und Superlativangaben („Nr. 1“, „bester“, „führend“) streichen.",
		Patterns: []Pattern{
			{Expr: `Spezialist(?:in|en|innen)?`, Risk: RiskMedium},
			{Expr: `(?:führend|renommiert|erfahrenst)` + adj + `\s+(?:Experten?|Expertin(?:nen)?|Spezialist(?:in|en)?|Arzt|Ärztin|Ärzte|Zahnarzt|Zahnärztin|Chirurg(?:in)?|Praxis|Klinik|Zentrum)`, Risk: RiskMedium},
			{Expr: `(?:der|die|das)\s+beste(?:n)?\s+(?:Arzt|Ärztin|Zahnarzt|Zahnärztin|Chirurg(?:in)?|Praxis|Klinik|Behandlung)`, Risk: RiskMedium},
			{Expr: `Deutschlands\s+(?:best|führend|erst|größt)(?:e|er|es)`, Risk: RiskMedium},
			{Expr: `(?:Nr\.\s*1|Nummer\s+(?:1|eins))`, Risk: RiskMedium},
			{Expr: `Top[-\s]?(?:Arzt|Ärztin|Mediziner(?:in)?|Chirurg(?:in)?|Zahnarzt|Zahnärztin|Spezialist(?:in)?)`, Risk: RiskMedium},
			{Expr: `Koryphäe`, Risk: RiskMedium},
			{Expr: `(?:tausende|zehntausende|hunderte)\s+(?:erfolgreiche|zufriedene)` + adj, Risk: RiskMedium},
			// Up to two words between the number and the noun: "über 55.000
			// erfolgreichen operativen Behandlungen".
			{Expr: `(?:über|mehr\s+als)\s+\d[\d.]*\s+(?:\p{L}+\s+){0,2}(?:Behandlungen|Eingriffe|Operationen|Patienten|Patientinnen|Augen)`, Risk: RiskMedium},
			{Expr: `Expert(?:e|en|in|innen)`, Risk: RiskLow},
			{Expr: `Prof(?:\.|essor(?:in)?)`, Risk: RiskLow},
		},
	},
	{
		ID:    "hwg-11-1-2",
		Law:   "§ 11 Abs. 1 Satz 1 Nr. 2 HWG",
		Title: "Empfehlung durch Fachleute oder Prominente",
		Scope: ScopeSentence,
		Question: "Does the sentence refer to a recommendation, endorsement, testing or use by doctors, dentists, pharmacists, scientists, " +
			"other health professionals or celebrities — for example 'recommended by doctors', 'dentists trust …', 'dermatologically recommended', " +
			"'developed by a professor', or 'the stars swear by it'? The practice's own doctors performing or explaining the treatment is not a recommendation.",
		Message: "Fachliche Empfehlung: Außerhalb der Fachkreise darf nicht mit Empfehlungen von Wissenschaftlern, im Gesundheitswesen Tätigen " +
			"oder bekannten Personen geworben werden.",
		Suggestion: "Empfehlungsaussagen („von Ärzten empfohlen“, „Zahnärzte vertrauen …“) entfernen.",
		Patterns: []Pattern{
			{Expr: `(?:ärztlich|zahnärztlich|fachärztlich|dermatologisch|klinisch|apothekerlich)\s+empfohlen` + adj, Risk: RiskMedium},
			{Expr: `von\s+(?:Ärzten|Ärztinnen|Zahnärzten|Zahnärztinnen|Apothekern|Apothekerinnen|Experten|Expertinnen|Dermatologen|Wissenschaftlern|Hebammen|Heilpraktikern|Fachleuten|Profis|Promis|Prominenten|Stars)\s+(?:empfohlen|entwickelt|getestet|geprüft|verwendet|eingesetzt|bevorzugt)`, Risk: RiskMedium},
			{Expr: `(?:Ärzte|Ärztinnen|Zahnärzte|Zahnärztinnen|Apotheker|Experten|Dermatologen|Wissenschaftler|Hebammen|Prominente|Promis|Stars)\s+(?:empfehlen|vertrauen|schwören|setzen\s+auf)`, Risk: RiskMedium},
			{Expr: `Empfehlung\s+(?:von|vom|des|der)\s+(?:Ärzten|Ärztin|Arztes|Zahnarztes|Experten|Professors?|Professorin)`, Risk: RiskMedium},
		},
	},
	{
		ID:    "hwg-11-1-3",
		Law:   "§ 11 Abs. 1 Satz 1 Nr. 3 HWG",
		Title: "Krankengeschichte",
		Scope: ScopeSentence,
		Question: "Does the sentence tell or refer to an individual patient's medical history or case — for example 'Mrs M., 52, had suffered from " +
			"back pain for years; after the treatment …' — especially in a dramatic or misleading way, or with symptom descriptions that invite self-diagnosis?",
		Message: "Krankengeschichte: Die Wiedergabe von Krankengeschichten ist außerhalb der Fachkreise unzulässig, wenn sie missbräuchlich, " +
			"abstoßend oder irreführend ist oder zu einer falschen Selbstdiagnose verleiten kann.",
		Suggestion: "Einzelfälle sachlich und ohne Heilungsversprechen schildern oder weglassen; keine Symptombeschreibungen, die zur Selbstdiagnose einladen.",
		Patterns: []Pattern{
			{Expr: `(?:Kranken|Patienten|Leidens)geschichten?`, Risk: RiskLow},
			{Expr: `Fall(?:bericht|beispiel|studie)(?:e|en|s)?`, Risk: RiskLow},
			{Expr: `(?:litt|litten|leidet|leiden)\s+(?:seit\s+(?:Jahren|Jahrzehnten|langem)|jahrelang|jahrzehntelang)`, Risk: RiskLow},
		},
	},
	{
		ID:    "hwg-11-1-7",
		Law:   "§ 11 Abs. 1 Satz 1 Nr. 7 HWG",
		Title: "Angstwerbung oder Gesundheitsversprechen",
		Scope: ScopeSentence,
		Question: "Does the sentence appeal to fear — suggesting that the reader's health will suffer, or that they risk harm, if they do not " +
			"use the medicine, device or treatment ('before it is too late', 'otherwise you risk …') — or promise a general gain in health, " +
			"vitality or quality of life beyond correcting the condition being treated? Describing what the treatment corrects is not such an appeal.",
		Message: "Angst- oder Gesundheitsappell: Unzulässig sind Aussagen, die nahelegen, die Gesundheit leide ohne das Mittel " +
			"oder werde durch seine Verwendung verbessert. Gilt für Arzneimittel und Medizinprodukte.",
		Suggestion: "Drohkulissen („bevor es zu spät ist“, „sonst drohen …“) und pauschale Gesundheitsversprechen streichen; sachlich über die Indikation informieren.",
		Patterns: []Pattern{
			{Expr: `bevor\s+es\s+zu\s+spät\s+ist`, Risk: RiskMedium},
			{Expr: `(?:sonst|andernfalls|ohne\s+(?:Behandlung|Therapie))\s+(?:drohen|droht|riskieren\s+Sie|kann\s+es\s+zu)`, Risk: RiskMedium},
			{Expr: `(?:gefährden|riskieren)\s+Sie\s+(?:Ihre|Ihr|Ihren)\s+(?:Gesundheit|Leben|Zähne|Augenlicht|Herz)`, Risk: RiskMedium},
			{Expr: `Ihre\s+Gesundheit\s+(?:steht\s+auf\s+dem\s+Spiel|ist\s+in\s+Gefahr)`, Risk: RiskMedium},
			{Expr: `(?:verbessert|steigert|fördert)\s+(?:Ihre\s+|die\s+)?(?:Gesundheit|Lebensqualität)`, Risk: RiskLow},
		},
	},
	{
		ID:    "hwg-11-1-11",
		Law:   "§ 11 Abs. 1 Satz 1 Nr. 11 HWG",
		Title: "Äußerungen Dritter",
		Scope: ScopeSentence,
		Question: "Does the sentence quote or refer to statements by patients or other third parties — testimonials, thank-you letters, reviews, " +
			"'our patients say …' — in particular statements about treatment results or effects?",
		Message: "Patientenstimmen: Äußerungen Dritter (Dankschreiben, Bewertungen, Erfahrungsberichte) sind außerhalb der Fachkreise unzulässig, " +
			"wenn sie missbräuchlich, abstoßend oder irreführend sind — etwa wenn sie Heilerfolge versprechen.",
		Suggestion: "Patientenstimmen auf den Service beschränken (Freundlichkeit, Wartezeit) und keine Wirk- oder Erfolgsaussagen von Patienten zitieren.",
		Patterns: []Pattern{
			{Expr: `(?:Patienten|Patientinnen|Kunden|Kundinnen)(?:stimmen|meinungen|bewertungen|berichte)`, Risk: RiskLow},
			{Expr: `Erfahrungsberichte?`, Risk: RiskLow},
			{Expr: `Dank(?:es)?schreiben`, Risk: RiskLow},
			{Expr: `Testimonials?`, Risk: RiskLow},
			{Expr: `(?:das|was)\s+sagen\s+unsere\s+(?:Patienten|Patientinnen|Kunden|Kundinnen)`, Risk: RiskLow},
		},
	},
	{
		ID:    "hwg-11-1-12",
		Law:   "§ 11 Abs. 1 Satz 1 Nr. 12, Satz 3 Nr. 2 HWG",
		Title: "Werbung an Kinder und Jugendliche",
		Scope: ScopeDocument,
		Question: "Is this text aimed exclusively or mainly at children under 14 — or, if it advertises cosmetic surgery or an aesthetic procedure, " +
			"at children or teenagers — for example by addressing them directly in child-oriented language?",
		Message: "Zielgruppe Kinder: Werbung, die sich ausschließlich oder überwiegend an Kinder unter 14 Jahren richtet, ist unzulässig; " +
			"für operative plastisch-chirurgische Eingriffe gilt das schon bei Kindern und Jugendlichen.",
		Suggestion: "Die Ansprache an Eltern bzw. Erwachsene richten.",
		Patterns: []Pattern{
			{Expr: `(?:liebe|hallo|hey)\s+(?:Kinder|Kids)`, Risk: RiskLow},
		},
	},
	{
		ID:       "hwg-11-1-13",
		Law:      "§ 11 Abs. 1 Satz 1 Nr. 13 HWG",
		Title:    "Gewinnspiel",
		Scope:    ScopeSentence,
		Question: "Does the sentence advertise a prize draw, raffle, lottery or other game of chance connected with a medicine, product or treatment — for example winning a treatment or a supply of a product?",
		Message: "Gewinnspiel: Preisausschreiben, Verlosungen und andere Zufallsverfahren sind unzulässig, wenn sie einer unzweckmäßigen oder " +
			"übermäßigen Verwendung von Arzneimitteln Vorschub leisten.",
		Suggestion: "Gewinnspiele nicht mit Arzneimitteln oder Behandlungen als Preis verknüpfen; bei Behandlungen als Gewinn auch § 7 HWG (Zuwendungen) prüfen.",
		Patterns: []Pattern{
			{Expr: `Gewinnspiel(?:e|en)?`, Risk: RiskMedium},
			{Expr: `(?:Verlosung(?:en)?|verlos(?:en|t))`, Risk: RiskMedium},
			{Expr: `Preisausschreiben`, Risk: RiskMedium},
			{Expr: `(?:zu\s+gewinnen|gewinnen\s+Sie)`, Risk: RiskMedium},
			{Expr: `Tombola`, Risk: RiskMedium},
		},
	},
	{
		ID:       "hwg-11-1-14",
		Law:      "§ 11 Abs. 1 Satz 1 Nr. 14, 15 HWG",
		Title:    "Proben und Gutscheine",
		Scope:    ScopeSentence,
		Question: "Does the sentence offer free samples, trial packs, sample products or vouchers for a medicine, product or treatment?",
		Message: "Proben und Gutscheine: Die Abgabe von Arzneimitteln, Mustern, Proben oder Gutscheinen dafür ist außerhalb der Fachkreise unzulässig; " +
			"für andere Mittel und Gegenstände gilt das bei nicht verlangter Abgabe.",
		Suggestion: "Proben- und Gutscheinangebote entfernen oder rechtlich prüfen (auch § 7 HWG: Zuwendungen).",
		Patterns: []Pattern{
			{Expr: `Gratis[-\s]?Proben?`, Risk: RiskMedium},
			{Expr: `kostenlos` + adj + `\s+(?:Proben?|Muster|Probepackung(?:en)?|Testpackung(?:en)?)`, Risk: RiskMedium},
			{Expr: `(?:Probepackung(?:en)?|Ärztemuster)`, Risk: RiskMedium},
			{Expr: `\p{L}*gutschein(?:e|en)?`, Risk: RiskMedium},
			{Expr: `gratis`, Risk: RiskLow},
		},
	},
	{
		ID:    "hwg-11-1-s3",
		Law:   "§ 11 Abs. 1 Satz 3 Nr. 1 HWG",
		Title: "Vorher-Nachher-Vergleich",
		Scope: ScopeSentence,
		Question: "Does the sentence show, announce or refer to a before-and-after comparison — pictures or descriptions — of a person's body " +
			"or appearance in connection with a cosmetic or aesthetic procedure?",
		Message: "Vorher-Nachher: Für operative plastisch-chirurgische Eingriffe ohne medizinische Notwendigkeit ist die Werbung mit vergleichenden " +
			"Darstellungen vor und nach dem Eingriff außerhalb der Fachkreise verboten. Bilder selbst prüft dieses Werkzeug nicht.",
		Suggestion: "Vorher-Nachher-Bilder und -Beschreibungen für ästhetische Eingriffe entfernen.",
		Patterns: []Pattern{
			{Expr: `vorher\s*[-–/&]?\s*(?:und\s+)?[-–]?\s*nachher` + `(?:[-\s]?(?:Bilder?|Fotos?|Vergleich(?:e)?|Galerie))?`, Risk: RiskMedium},
			{Expr: `vor\s+und\s+nach\s+(?:dem|der|einem|einer)\s+(?:Eingriff|OP|Operation|Behandlung|Korrektur|Straffung|Vergrößerung|Verkleinerung|Absaugung)`, Risk: RiskMedium},
			{Expr: `before\s*[-–/&]?\s*(?:and\s+)?after`, Risk: RiskMedium},
		},
	},
	{
		ID:    "hwg-11-2",
		Law:   "§ 11 Abs. 2 HWG",
		Title: "Wirkungsvergleich",
		Scope: ScopeSentence,
		Question: "Does the sentence claim that a medicine, product or treatment works better than, as well as, or can replace a different " +
			"medicine or treatment — for example 'better than cortisone', 'gentler than conventional surgery', 'replaces surgery', 'as effective " +
			"as an injection'? Merely naming another option, or explaining how two methods differ without claiming one works better, is not such a claim.",
		Message: "Wirkungsvergleich: Außerhalb der Fachkreise darf für Arzneimittel nicht mit Angaben geworben werden, die nahelegen, die Wirkung " +
			"entspreche einem anderen Arzneimittel oder einer anderen Behandlung oder sei ihr überlegen. Für Behandlungen muss ein solcher Vergleich jedenfalls belegbar sein.",
		Suggestion: "Vergleiche mit anderen Mitteln oder Behandlungen („besser als Kortison“, „ersetzt die OP“) streichen.",
		Patterns: []Pattern{
			{Expr: `(?:besser|wirksamer|stärker|effektiver|schneller|sanfter|schonender)\s+als\s+(?:herkömmliche\p{L}*|klassische\p{L}*|andere\p{L}*|Kortison|Cortison|Antibiotika|Operationen?|OPs?|Spritzen?|Tabletten|Medikamente)`, Risk: RiskMedium},
			{Expr: `ersetzt\s+(?:die\s+|eine\s+|jede\s+)?(?:Operation|OP|Spritze|Tabletten|Medikamente|Therapie|Behandlung)`, Risk: RiskMedium},
			{Expr: `(?:statt|anstatt|ohne)\s+(?:Kortison|Cortison|Antibiotika)`, Risk: RiskMedium},
			{Expr: `(?:genauso|ebenso)\s+(?:wirksam|gut|effektiv)\s+wie`, Risk: RiskMedium},
			{Expr: `(?:Alternative|Ersatz)\s+zu(?:r|m)?\s+(?:Operation|OP|Spritze|Kortison|Cortison|Medikamenten)`, Risk: RiskLow},
		},
	},
}
