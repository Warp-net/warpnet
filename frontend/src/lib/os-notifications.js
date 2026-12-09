// SPDX-License-Identifier: AGPL-3.0-or-later

// Messages and replies that arrive while the app window is out of sight raise
// an OS notification. Messages from people outside the circle wait as message
// requests and raise none, the same as they leave the chats badge dark.
const NOTIFIED_TYPES = new Set(["message", "reply"]);

// notificationLink is the route a click on the OS notification opens.
export function notificationLink(n) {
    if (n.type === "reply" && n.tweet_id) {
        return `/tweets/${encodeURIComponent(n.tweet_id)}?u=${encodeURIComponent(n.user_id || "")}`;
    }
    return "/messages";
}

// createOsNotifier returns a notifications subscriber that shows each new
// unread message or reply once. Anything already listed when the app started
// is old news and stays quiet.
export function createOsNotifier({show, isAway, isUnfamiliar, now = Date.now}) {
    const since = now();
    const seen = new Set();
    return async (resp) => {
        for (const n of (resp && resp.notifications) || []) {
            if (!n || !n.id || seen.has(n.id)) continue;
            seen.add(n.id);
            if (n.is_read || !NOTIFIED_TYPES.has(n.type)) continue;
            if (!(new Date(n.created_at).getTime() >= since) || !isAway()) continue;
            if (n.type === "message" && n.actor_id && await isUnfamiliar(n.actor_id)) continue;
            show(n);
        }
    };
}
