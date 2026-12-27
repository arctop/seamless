package console

// Attention on the desktop (plan:console-next I4): what waits on the owner,
// said beyond the page in front of them. Most of it is the browser's, in
// static/attention.js; the server's part is one frame.
//
//   - The count. What waits is counted once (internal/ownerneeds, through
//     navCounts), drawn as the badge on Home's row in the sidebar, and carried
//     to an open page by the event stream's counts frame (sse.go's navBadges).
//     The tab's title and its icon show that badge (navigation.js's
//     waitingNow), so they can say no other number than the sidebar does. The
//     title is a page's name with the count ahead of it only as it is shown:
//     SeamConsole.title sets and gives the name alone.
//   - What rose. The frame also says how many of each kind wait. A kind that
//     went up is said in fixed words with the screen that acts on it: as a
//     toast, and as a notification where the owner turned those on. It is read
//     from the counts and not from the events, for two reasons: a lapsed claim
//     has no event (a lease runs out by itself; the stream counts again as the
//     next one does), and an event does not say whom it waits on (a gate set
//     on a reviewer is the same task.transition as one set on the owner). And
//     the counts are read through the request's handle, so a locked project's
//     items move none of them.
//   - Out of sight. A hidden page holds no stream (layout.html). One hidden
//     tab of a browser asks for the frame once a minute (sse.go's countsOnce),
//     and only while no console tab is in sight. The request is a read on the
//     event stream's path, which is what keeps it from looking like the owner:
//     it moves no last-seen stamp (only POST /console/since does), extends no
//     sign-in, unlock or lease (each ends at a time set when it began), and the
//     updater's activity count leaves that path out.
//   - Notifications are off until the owner turns them on in Settings >
//     Experience, in that browser (templates/settings_attention.html).
//
// The owner's own agents read the same count in their briefings
// (internal/retrieve's NEEDS YOU line). A consumer outside the console (a push
// sender, a phone) is told by internal/notify, which signals the same kinds
// (ownerneeds.Kinds) from the same items, and resumes where a page only counts
// again.
