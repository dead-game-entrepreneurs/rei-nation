package nbastreetv3

import (
	"net/http"
	"strconv"
)

// webPort serves the documents the menus download over HTTP. The account screens
// show the TOS_URL document before account creation (offer.const, SubmitTOS).
const webPort = 21080

// offerPage wraps text in a WebOffer news command. The parser (0x4ee230) reads
// the CMD block and takes the text after "%}"; without one the screen closes.
func offerPage(title, text string) string {
	return "%{ CMD=news\nTITLE=" + title + "\n%}\n" + text + "\n"
}

const playHelp = "World Challenge changes your Rep and pays Street Points. " +
	"Quitting a game counts as a loss.\n\nYou can pause 3 times per game, but only while you have the ball."

var webDocuments = map[string]string{
	"/tos.txt": offerPage("Terms of Service", "This is a community server for NBA Street V3. "+
		"Use a password you do not use anywhere else. Be respectful to other players."),
	"/privacy.txt": offerPage("Privacy", "The server stores your account name, a hashed password, "+
		"your e-mail address if you give one, and your personas."),
	"/faq.txt": offerPage("FAQ", playHelp),
	// Players see the help here, because no menu they can open leads to the FAQ.
	"/news.txt": offerPage("News", "Welcome back to NBA Street V3!\n\n"+playHelp),
}

func (l *lobby) webURL(path string) string {
	return "http://" + l.env.PublicIP.String() + ":" + strconv.Itoa(webPort) + path
}

func (l *lobby) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	l.env.Log.Debug("web request", "remote", r.RemoteAddr, "path", r.URL.Path)
	body, ok := webDocuments[r.URL.Path]
	if !ok || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if r.Method == http.MethodGet {
		w.Write([]byte(body))
	}
}
