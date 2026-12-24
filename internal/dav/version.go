package dav

// Release is this program's version, MAJOR.MINOR.PATCH, tagged vMAJOR.MINOR.PATCH in git and
// reported by GET /.health as "release", by piru-backup version and in the line logged at start.
// Every release that changes what the server does moves it: PATCH for a fix, MINOR for something
// new that Piru and the data directory keep working with, MAJOR when a request Piru sends stops
// working or a data directory needs converting.
const Release = "1.0.0"
