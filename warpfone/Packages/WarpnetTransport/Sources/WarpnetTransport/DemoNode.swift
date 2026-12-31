import Foundation

/// The paired node of the demo mode. It answers the requests the app sends
/// with the same wire shapes a member node uses, from a handful of sample
/// users and tweets held in memory. Nothing is sent anywhere and nothing is
/// stored: the demo starts over with every new `DemoNode`.
final class DemoNode: @unchecked Sendable {
  typealias Object = [String: Any]

  static let ownerId = "01KDEM0000000000000000000A"
  static let nodeId = "12D3KooWDemoNode"

  private static let accepted = #"{"code":0,"message":"Accepted"}"#
  private static let failureCode = 500
  private static let endCursor = "end"
  private static let retweetPrefix = "RT:"
  private static let defaultReaction = "❤️"
  private static let crockford = Array("0123456789ABCDEFGHJKMNPQRSTVWXYZ")

  private let lock = NSLock()
  private let clock = ISO8601DateFormatter()
  private var sequence: Int64 = 0
  private var users: [Object] = []
  private var tweets: [Object] = []
  private var retweets: [String: [String: Date]] = [:]
  private var reactions: [String: [String: String]] = [:]
  private var reacted: [Object] = []
  private var views: [String: Int] = [:]
  private var follows: [(follower: String, followee: String)] = []
  private var bookmarks: [Object] = []
  private var chats: [Object] = []
  private var messages: [String: [Object]] = [:]
  private var notifications: [Object] = []
  private var files: [String: String] = [:]
  private var blocks: [String] = []
  private var mutes: [String] = []
  private var filters: [Object] = []
  private var votes: [String: [String: Int]] = [:]

  init() {
    seed()
  }

  func handle(protocolId: String, envelope: String) -> String {
    lock.lock()
    defer { lock.unlock() }
    let parsed = try? JSONSerialization.jsonObject(with: Data(envelope.utf8)) as? Object
    let body = parsed?["body"] as? Object ?? [:]
    do {
      return try route(protocolId, body)
    } catch let DemoFailure.message(text) {
      return failure(text)
    } catch {
      return failure("bad request")
    }
  }

  private func route(_ protocolId: String, _ body: Object) throws -> String {
    let owner = Self.ownerId
    switch protocolId {
    case ProtocolIds.PRIVATE_POST_PAIR:
      return "[]"
    case ProtocolIds.PRIVATE_DELETE_DEVICE, ProtocolIds.PRIVATE_POST_LOGOUT, ProtocolIds.PUBLIC_POST_REPORT,
         ProtocolIds.PRIVATE_POST_SUBSCRIBE_USER, ProtocolIds.PRIVATE_POST_UNSUBSCRIBE_USER,
         ProtocolIds.PRIVATE_POST_FOLLOW_REQUEST_AUTHORIZE, ProtocolIds.PRIVATE_POST_FOLLOW_REQUEST_REJECT:
      return Self.accepted

    case ProtocolIds.PUBLIC_GET_USER:
      return json(try user(string(body, "user_id")))
    case ProtocolIds.PRIVATE_POST_USER:
      return json(updateProfile(body))
    case ProtocolIds.PRIVATE_GET_USER_STATUS:
      let id = string(body, "user_id")
      return json(["user_id": id, "is_online": users.contains { $0["id"] as? String == id }])
    case ProtocolIds.PUBLIC_GET_USERS:
      return json(["users": try others().map(user), "cursor": Self.endCursor])
    case ProtocolIds.PUBLIC_GET_WHOTOFOLLOW:
      let unfollowed = others().filter { id in !follows.contains { $0 == (owner, id) } }
      return json(["users": try unfollowed.map(user), "cursor": Self.endCursor])
    case ProtocolIds.PUBLIC_GET_USERS_SEARCH:
      let query = string(body, "query").trimmingCharacters(in: .whitespaces).replacingOccurrences(of: "@", with: "")
      let found = users.compactMap { $0["id"] as? String }.filter { id in
        query.isEmpty || (users.first { $0["id"] as? String == id }?["username"] as? String ?? "").localizedCaseInsensitiveContains(query)
      }
      return json(["users": try found.map(user), "cursor": Self.endCursor])
    case ProtocolIds.PRIVATE_GET_TRUST:
      let ids = body["user_ids"] as? [String] ?? []
      return json(["users": Dictionary(uniqueKeysWithValues: ids.map { ($0, ["is_trusted": true]) })])

    case ProtocolIds.PUBLIC_POST_FOLLOW:
      let pair = (string(body, "follower_id"), string(body, "following_id"))
      if !follows.contains(where: { $0 == pair }) {
        follows.append(pair)
      }
      return Self.accepted
    case ProtocolIds.PUBLIC_POST_UNFOLLOW:
      let pair = (string(body, "follower_id"), string(body, "following_id"))
      follows.removeAll { $0 == pair }
      return Self.accepted
    case ProtocolIds.PUBLIC_POST_IS_FOLLOWING:
      let id = string(body, "user_id")
      return json(["is_following": follows.contains { $0 == (owner, id) }])
    case ProtocolIds.PUBLIC_POST_IS_FOLLOWER:
      let id = string(body, "user_id")
      return json(["is_follower": follows.contains { $0 == (id, owner) }])
    case ProtocolIds.PUBLIC_GET_FOLLOWERS:
      let id = string(body, "user_id")
      return json(["followers": follows.filter { $0.followee == id }.map(\.follower), "cursor": Self.endCursor, "following_id": id])
    case ProtocolIds.PUBLIC_GET_FOLLOWINGS:
      let id = string(body, "user_id")
      return json(["followings": follows.filter { $0.follower == id }.map(\.followee), "cursor": Self.endCursor, "follower_id": id])
    case ProtocolIds.PRIVATE_GET_FOLLOW_REQUESTS:
      return json(["follower_ids": [String](), "cursor": Self.endCursor])

    case ProtocolIds.PRIVATE_GET_TIMELINE:
      return json(["tweets": homeTimeline(), "cursor": Self.endCursor])
    case ProtocolIds.PUBLIC_GET_TWEETS:
      return json(["tweets": listTweets(body), "cursor": Self.endCursor])
    case ProtocolIds.PUBLIC_GET_TWEET:
      return json(try tweet(string(body, "tweet_id")))
    case ProtocolIds.PUBLIC_GET_TWEET_STATS:
      return json(stats(string(body, "tweet_id")))
    case ProtocolIds.PRIVATE_POST_TWEET:
      return json(try postTweet(body))
    case ProtocolIds.PRIVATE_POST_TWEET_EDIT:
      var edited = try tweet(string(body, "tweet_id"))
      edited["text"] = string(body, "text")
      edited["updated_at"] = now()
      replaceTweet(edited)
      return json(edited)
    case ProtocolIds.PRIVATE_DELETE_TWEET:
      let id = string(body, "tweet_id")
      tweets.removeAll { $0["id"] as? String == id }
      retweets[id] = nil
      bookmarks.removeAll { $0["tweet_id"] as? String == id }
      return Self.accepted
    case ProtocolIds.PUBLIC_POST_PIN, ProtocolIds.PUBLIC_POST_UNPIN:
      var pinned = try tweet(string(body, "tweet_id"))
      pinned["pinned"] = protocolId == ProtocolIds.PUBLIC_POST_PIN
      replaceTweet(pinned)
      return Self.accepted
    case ProtocolIds.PUBLIC_POST_RETWEET:
      return json(["count": try retweet(body)])
    case ProtocolIds.PUBLIC_POST_UNRETWEET:
      let id = string(body, "tweet_id")
      retweets[id]?[string(body, "retweeter_id")] = nil
      return json(["count": retweets[id]?.count ?? 0])
    case ProtocolIds.PUBLIC_POST_REACT:
      let id = string(body, "tweet_id")
      let emoji = string(body, "emoji")
      try react(id, string(body, "owner_id"), emoji.isEmpty ? Self.defaultReaction : emoji)
      return json(reactionsCount(id))
    case ProtocolIds.PUBLIC_POST_UNREACT:
      let id = string(body, "tweet_id")
      let reactor = string(body, "owner_id")
      reactions[id]?[reactor] = nil
      reacted.removeAll { $0["tweet_id"] as? String == id && $0["user_id"] as? String == reactor }
      return json(reactionsCount(id))
    case ProtocolIds.PUBLIC_POST_VIEW:
      let id = string(body, "tweet_id")
      views[id, default: 0] += 1
      return json(["count": views[id] ?? 0])
    case ProtocolIds.PUBLIC_GET_TWEET_REACTORS:
      return json(["users": try (reactions[string(body, "tweet_id")] ?? [:]).keys.sorted().map(user), "cursor": Self.endCursor])
    case ProtocolIds.PUBLIC_GET_TWEET_RETWEETERS:
      return json(["users": try (retweets[string(body, "tweet_id")] ?? [:]).keys.sorted().map(user), "cursor": Self.endCursor])
    case ProtocolIds.PUBLIC_GET_POLL:
      return json(poll(string(body, "tweet_id"), int(body, "options_num")))
    case ProtocolIds.PUBLIC_POST_POLL_VOTE:
      let id = string(body, "tweet_id")
      votes[id, default: [:]][string(body, "owner_id")] = int(body, "option")
      return json(poll(id, int(body, "options_num")))

    case ProtocolIds.PRIVATE_POST_BOOKMARK:
      let id = string(body, "tweet_id")
      bookmarks.removeAll { $0["tweet_id"] as? String == id }
      bookmarks.insert(["user_id": string(body, "user_id"), "tweet_id": id, "owner_user_id": string(body, "owner_user_id"), "created_at": now()], at: 0)
      return Self.accepted
    case ProtocolIds.PRIVATE_POST_UNBOOKMARK:
      let id = string(body, "tweet_id")
      bookmarks.removeAll { $0["tweet_id"] as? String == id }
      return Self.accepted
    case ProtocolIds.PRIVATE_GET_BOOKMARKS:
      return json(["items": bookmarks, "cursor": Self.endCursor])
    case ProtocolIds.PRIVATE_GET_REACTIONS:
      return json(["items": Array(reacted.filter { $0["user_id"] as? String == owner }.reversed()), "cursor": Self.endCursor])

    case ProtocolIds.PRIVATE_GET_NOTIFICATIONS:
      let unread = notifications.filter { !($0["is_read"] as? Bool ?? false) }.count
      return json(["notifications": Array(notifications.reversed()), "cursor": Self.endCursor, "unread_count": unread])
    case ProtocolIds.PRIVATE_GET_PUSHES:
      return json(["notifications": [Object](), "cursor": Self.endCursor, "unread_count": 0])
    case ProtocolIds.PRIVATE_GET_NOTIFICATION:
      let id = string(body, "notification_id")
      guard let found = notifications.first(where: { $0["id"] as? String == id }) else {
        throw DemoFailure.message("notification not found")
      }
      return json(found)
    case ProtocolIds.PRIVATE_POST_NOTIFICATION_READ:
      let id = string(body, "notification_id")
      notifications = notifications.map { $0["id"] as? String == id ? $0.merging(["is_read": true]) { $1 } : $0 }
      return Self.accepted
    case ProtocolIds.PRIVATE_POST_NOTIFICATIONS_READ:
      notifications = notifications.map { $0.merging(["is_read": true]) { $1 } }
      return Self.accepted

    case ProtocolIds.PRIVATE_POST_SETTINGS_BLOCK:
      blocks.append(string(body, "blockee_id"))
      return Self.accepted
    case ProtocolIds.PRIVATE_POST_SETTINGS_UNBLOCK:
      blocks.removeAll { $0 == string(body, "blockee_id") }
      return Self.accepted
    case ProtocolIds.PRIVATE_GET_SETTINGS_BLOCKS:
      return json(["ids": blocks, "cursor": Self.endCursor])
    case ProtocolIds.PRIVATE_POST_SETTINGS_MUTE:
      mutes.append(string(body, "mutee_id"))
      return Self.accepted
    case ProtocolIds.PRIVATE_POST_SETTINGS_UNMUTE:
      mutes.removeAll { $0 == string(body, "mutee_id") }
      return Self.accepted
    case ProtocolIds.PRIVATE_GET_SETTINGS_MUTES:
      return json(["ids": mutes, "cursor": Self.endCursor])
    case ProtocolIds.PRIVATE_GET_SETTINGS_GATEWAY:
      return "{}"

    case ProtocolIds.PRIVATE_GET_SETTINGS_FILTERS:
      return json(["filters": filters, "cursor": Self.endCursor])
    case ProtocolIds.PRIVATE_GET_SETTINGS_FILTER:
      let id = string(body, "filter_id")
      guard let found = filters.first(where: { $0["id"] as? String == id }) else {
        throw DemoFailure.message("filter not found")
      }
      return json(found)
    case ProtocolIds.PRIVATE_POST_SETTINGS_FILTER, ProtocolIds.PRIVATE_POST_SETTINGS_FILTER_UPDATE:
      return json(saveFilter(body))
    case ProtocolIds.PRIVATE_DELETE_SETTINGS_FILTER:
      let id = string(body, "filter_id")
      filters.removeAll { $0["id"] as? String == id }
      return Self.accepted
    case ProtocolIds.PRIVATE_POST_SETTINGS_FILTER_KEYWORD:
      let id = string(body, "filter_id")
      guard let index = filters.firstIndex(where: { $0["id"] as? String == id }) else {
        throw DemoFailure.message("filter not found")
      }
      let keyword: Object = ["id": newId(), "keyword": string(body, "keyword"), "whole_word": body["whole_word"] as? Bool ?? false]
      filters[index]["keywords"] = (filters[index]["keywords"] as? [Object] ?? []) + [keyword]
      return json(keyword)
    case ProtocolIds.PRIVATE_POST_SETTINGS_FILTER_KEYWORD_UPDATE:
      let id = string(body, "keyword_id")
      let keyword: Object = ["id": id, "keyword": string(body, "keyword"), "whole_word": body["whole_word"] as? Bool ?? false]
      filters = filters.map { filter in
        var updated = filter
        updated["keywords"] = (filter["keywords"] as? [Object] ?? []).map { $0["id"] as? String == id ? keyword : $0 }
        return updated
      }
      return json(keyword)
    case ProtocolIds.PRIVATE_DELETE_SETTINGS_FILTER_KEYWORD:
      let id = string(body, "keyword_id")
      filters = filters.map { filter in
        var updated = filter
        updated["keywords"] = (filter["keywords"] as? [Object] ?? []).filter { $0["id"] as? String != id }
        return updated
      }
      return Self.accepted

    case ProtocolIds.PUBLIC_GET_VOICES, ProtocolIds.PRIVATE_GET_VOICE_UPDATES:
      return json(["voices": [Object](), "cursor": Self.endCursor])
    case ProtocolIds.PRIVATE_GET_VOICE_SEARCH, ProtocolIds.PUBLIC_GET_VOICE_STATUS:
      return json([:])

    case ProtocolIds.PUBLIC_POST_CHAT:
      return json(openChat(string(body, "other_user_id")))
    case ProtocolIds.PRIVATE_GET_CHATS:
      return json(["chats": chats.sorted { string($0, "updated_at") > string($1, "updated_at") }, "cursor": Self.endCursor])
    case ProtocolIds.PRIVATE_DELETE_CHAT:
      let id = string(body, "chat_id")
      chats.removeAll { $0["id"] as? String == id }
      messages[id] = nil
      return Self.accepted
    case ProtocolIds.PRIVATE_GET_MESSAGES:
      let id = string(body, "chat_id")
      return json(["chat_id": id, "cursor": Self.endCursor, "messages": Array((messages[id] ?? []).reversed())])
    case ProtocolIds.PUBLIC_POST_MESSAGE:
      return json(try sendMessage(body))
    case ProtocolIds.PRIVATE_DELETE_MESSAGE:
      let id = string(body, "id")
      messages[string(body, "chat_id")]?.removeAll { $0["id"] as? String == id }
      return Self.accepted

    case ProtocolIds.PRIVATE_POST_UPLOAD_IMAGE, ProtocolIds.PRIVATE_POST_UPLOAD_CHAT_IMAGE:
      let keys = (1 ... 4).map { n -> String in
        let file = string(body, "image\(n)")
        return file.isEmpty ? "" : store(file, mime: "image/jpeg")
      }
      return json(["key1": keys[0], "key2": keys[1], "key3": keys[2], "key4": keys[3]])
    case ProtocolIds.PRIVATE_POST_UPLOAD_VIDEO, ProtocolIds.PRIVATE_POST_UPLOAD_CHAT_VIDEO:
      return json(["key": store(string(body, "video"), mime: "video/mp4")])
    case ProtocolIds.PUBLIC_GET_IMAGE, ProtocolIds.PUBLIC_GET_CHAT_IMAGE:
      return json(["file": files[string(body, "key")] ?? ""])
    case ProtocolIds.PUBLIC_GET_VIDEO, ProtocolIds.PUBLIC_GET_CHAT_VIDEO:
      let file = files[string(body, "key")] ?? ""
      return json(["file": file, "size": file.utf8.count])

    default:
      return failure("not available in the demo")
    }
  }

  private func others() -> [String] {
    users.compactMap { $0["id"] as? String }.filter { $0 != Self.ownerId }
  }

  private func user(_ id: String) throws -> Object {
    guard var found = users.first(where: { $0["id"] as? String == id }) else {
      throw DemoFailure.message("user not found")
    }
    found["followers_count"] = follows.filter { $0.followee == id }.count
    found["followings_count"] = follows.filter { $0.follower == id }.count
    found["tweets_count"] = tweets.filter { string($0, "user_id") == id && string($0, "parent_id").isEmpty }.count
    return found
  }

  private func updateProfile(_ body: Object) -> Object {
    guard let index = users.firstIndex(where: { $0["id"] as? String == Self.ownerId }) else { return [:] }
    for key in ["bio", "avatar_key", "background_image_key", "website", "birthdate", "metadata"] {
      if let value = body[key], !(value is NSNull) {
        users[index][key] = value
      }
    }
    if let username = body["username"] as? String, !username.isEmpty {
      users[index]["username"] = username
    }
    users[index]["updated_at"] = now()
    return users[index]
  }

  private func tweet(_ id: String) throws -> Object {
    let tweetId = id.hasPrefix(Self.retweetPrefix) ? String(id.dropFirst(Self.retweetPrefix.count)) : id
    guard let found = tweets.first(where: { $0["id"] as? String == tweetId }) else {
      throw DemoFailure.message("tweet not found")
    }
    return found
  }

  private func replaceTweet(_ tweet: Object) {
    guard let index = tweets.firstIndex(where: { $0["id"] as? String == tweet["id"] as? String }) else { return }
    tweets[index] = tweet
  }

  private func homeTimeline() -> [Object] {
    let authors = Set(follows.filter { $0.follower == Self.ownerId }.map(\.followee) + [Self.ownerId])
    return feed(tweets.filter { authors.contains(string($0, "user_id")) }) { authors.contains($0) }
  }

  private func listTweets(_ body: Object) -> [Object] {
    var parent = string(body, "parent_id")
    if parent.isEmpty {
      parent = string(body, "root_id")
    }
    if parent.hasPrefix(Self.retweetPrefix) {
      parent = String(parent.dropFirst(Self.retweetPrefix.count))
    }
    if !parent.isEmpty {
      return tweets.filter { string($0, "parent_id") == parent }
    }
    let author = string(body, "user_id")
    return feed(tweets.filter { string($0, "user_id") == author }) { $0 == author }
  }

  private func feed(_ own: [Object], sharedBy: (String) -> Bool) -> [Object] {
    var entries = own.filter { string($0, "parent_id").isEmpty }.map { ($0, date(string($0, "created_at"))) }
    for (id, by) in retweets {
      guard let original = tweets.first(where: { $0["id"] as? String == id }) else { continue }
      for (user, at) in by where sharedBy(user) {
        entries.append((original.merging(["retweeted_by": user]) { $1 }, at))
      }
    }
    return entries.sorted { $0.1 > $1.1 }.map(\.0)
  }

  private func stats(_ id: String) -> Object {
    let tweetId = id.hasPrefix(Self.retweetPrefix) ? String(id.dropFirst(Self.retweetPrefix.count)) : id
    let count = reactionsCount(tweetId)
    return [
      "tweet_id": tweetId,
      "retweets_count": retweets[tweetId]?.count ?? 0,
      "reactions_count": count["count"] ?? 0,
      "replies_count": tweets.filter { string($0, "parent_id") == tweetId }.count,
      "views_count": views[tweetId] ?? 0,
      "reactions": count["reactions"] ?? [String: Int](),
      "my_reaction": reactions[tweetId]?[Self.ownerId] ?? "",
    ]
  }

  private func reactionsCount(_ tweetId: String) -> Object {
    let byUser = reactions[tweetId] ?? [:]
    return ["count": byUser.count, "reactions": Dictionary(grouping: byUser.values) { $0 }.mapValues(\.count)]
  }

  private func postTweet(_ draft: Object) throws -> Object {
    var created = draft
    let parentId = string(draft, "parent_id")
    if !parentId.isEmpty {
      let parent = try tweet(parentId)
      let root = string(parent, "root_id")
      created["root_id"] = root.isEmpty ? string(parent, "id") : root
      created["parent_user_id"] = string(parent, "user_id")
    } else {
      created["root_id"] = ""
    }
    created["id"] = newId()
    created["created_at"] = now()
    created["user_id"] = Self.ownerId
    created["username"] = (try? user(Self.ownerId))?["username"] ?? "demo"
    tweets.append(created)
    return created
  }

  private func retweet(_ payload: Object) throws -> Int {
    let quoted = string(payload, "quoted_tweet_id")
    let source = try tweet(quoted.isEmpty ? string(payload, "id") : quoted)
    let sourceId = string(source, "id")
    let by = string(payload, "retweeted_by")
    let retweeter = by.isEmpty ? Self.ownerId : by
    if quoted.isEmpty {
      retweets[sourceId, default: [:]][retweeter] = Date()
    } else {
      tweets.append([
        "id": newId(),
        "created_at": now(),
        "root_id": "",
        "text": string(payload, "text"),
        "user_id": retweeter,
        "username": (try? user(retweeter))?["username"] ?? "",
        "quoted_tweet_id": sourceId,
        "quoted_user_id": string(source, "user_id"),
      ])
    }
    return retweets[sourceId]?.count ?? 0
  }

  private func react(_ tweetId: String, _ userId: String, _ emoji: String) throws {
    let found = try tweet(tweetId)
    let id = string(found, "id")
    reactions[id, default: [:]][userId] = emoji
    reacted.removeAll { $0["tweet_id"] as? String == id && $0["user_id"] as? String == userId }
    reacted.append(["user_id": userId, "tweet_id": id, "owner_user_id": string(found, "user_id"), "created_at": now()])
  }

  private func poll(_ tweetId: String, _ optionsNum: Int) -> Object {
    let cast = votes[tweetId] ?? [:]
    var result: Object = [
      "tweet_id": tweetId,
      "votes": (0 ..< max(optionsNum, 0)).map { option in cast.values.filter { $0 == option }.count },
      "total_votes": cast.count,
    ]
    if let mine = cast[Self.ownerId] {
      result["voted_option"] = mine
    }
    return result
  }

  private func saveFilter(_ body: Object) -> Object {
    var saved = body
    let id = string(body, "id")
    saved["id"] = id.isEmpty ? newId() : id
    saved["user_id"] = Self.ownerId
    saved["keywords"] = (body["keywords"] as? [Object] ?? []).map { keyword in
      string(keyword, "id").isEmpty ? keyword.merging(["id": newId()]) { $1 } : keyword
    }
    filters.removeAll { $0["id"] as? String == saved["id"] as? String }
    filters.append(saved)
    return saved
  }

  private func openChat(_ otherUserId: String) -> Object {
    if let existing = chats.first(where: { $0["other_user_id"] as? String == otherUserId }) {
      return existing
    }
    let at = now()
    let chat: Object = ["id": newId(), "owner_id": Self.ownerId, "other_user_id": otherUserId, "last_message": "", "created_at": at, "updated_at": at]
    chats.append(chat)
    return chat
  }

  private func sendMessage(_ body: Object) throws -> Object {
    let chatId = string(body, "chat_id")
    guard let index = chats.firstIndex(where: { $0["id"] as? String == chatId }) else {
      throw DemoFailure.message("chat not found")
    }
    let other = string(chats[index], "other_user_id")
    var sent: Object = [
      "id": newId(),
      "chat_id": chatId,
      "sender_id": Self.ownerId,
      "receiver_id": other,
      "text": string(body, "text"),
      "created_at": now(),
      "status": "delivered",
    ]
    if let images = body["image_keys"] as? [String] {
      sent["image_keys"] = images
    }
    if let video = body["video_key"] as? String {
      sent["video_key"] = video
    }
    let reply: Object = [
      "id": newId(),
      "chat_id": chatId,
      "sender_id": other,
      "receiver_id": Self.ownerId,
      "text": "Got it! In the demo every message stays on your phone.",
      "created_at": now(),
      "status": "delivered",
    ]
    messages[chatId, default: []].append(contentsOf: [sent, reply])
    chats[index]["last_message"] = reply["text"]
    chats[index]["updated_at"] = reply["created_at"]
    return sent
  }

  private func store(_ file: String, mime: String) -> String {
    let key = newId()
    files[key] = file.contains(",") ? file : "\(mime),\(file)"
    return key
  }

  private func seed() {
    let start = Date()
    func ago(_ minutes: Double) -> Date {
      start.addingTimeInterval(-minutes * 60)
    }

    addUser(Self.ownerId, "demo", "Trying Warpnet in the demo mode. Nothing here leaves this phone.", Self.nodeId, ago(600))
    let alice = addUser(newId(ago(590)), "alice", "Peer-to-peer enthusiast. Ask me anything about Warpnet.", "\(Self.nodeId)A", ago(590))
    let bob = addUser(newId(ago(580)), "bob", "Runs his node on a Raspberry Pi.", "\(Self.nodeId)B", ago(580))
    let carol = addUser(newId(ago(570)), "carol", "Photos, trains and long walks.", "\(Self.nodeId)C", ago(570))

    follows = [(Self.ownerId, alice), (Self.ownerId, bob), (alice, Self.ownerId), (bob, alice), (carol, alice), (carol, bob)]

    let welcome = addTweet(alice, "Welcome to Warpnet! Every account here is a node its owner runs. No servers, no ads, no algorithm deciding what you see.", ago(300))
    let pi = addTweet(bob, "My node has been running on a Raspberry Pi for a month now. It barely gets warm.", ago(240))
    addTweet(carol, "Tip: follow people to fill your home feed. Try following me!", ago(180))
    let hello = addTweet(Self.ownerId, "Hello from the demo! This is my first tweet.", ago(120))
    let reply = addTweet(alice, "Welcome aboard! 👋", ago(60), parent: hello)
    addTweet(bob, "Where does your node live?", ago(30),
             poll: ["options": ["Laptop", "Desktop", "Raspberry Pi"], "expires_at": clock.string(from: start.addingTimeInterval(86400))])

    retweets[welcome] = [bob: ago(200)]
    reactions[welcome] = [Self.ownerId: Self.defaultReaction, bob: "🔥"]
    reacted.append(["user_id": Self.ownerId, "tweet_id": welcome, "owner_user_id": alice, "created_at": clock.string(from: ago(290))])
    reactions[pi] = [alice: Self.defaultReaction]
    reactions[hello] = [bob: Self.defaultReaction, alice: "🎉"]
    views = [welcome: 42, pi: 17, hello: 3]

    addNotification("follow", alice, nil, ago(590))
    addNotification("reaction", bob, hello, ago(90))
    addNotification("reply", alice, reply, ago(60))

    let chatId = newId(ago(50))
    let greeting = "Hi! Send me a message, in the demo I answer right away."
    let at = clock.string(from: ago(50))
    chats = [["id": chatId, "owner_id": Self.ownerId, "other_user_id": alice, "last_message": greeting, "created_at": at, "updated_at": at]]
    messages[chatId] = [["id": newId(ago(50)), "chat_id": chatId, "sender_id": alice, "receiver_id": Self.ownerId, "text": greeting, "created_at": at, "status": "delivered"]]
  }

  @discardableResult
  private func addUser(_ id: String, _ username: String, _ bio: String, _ nodeId: String, _ at: Date) -> String {
    users.append(["id": id, "username": username, "bio": bio, "created_at": clock.string(from: at), "node_id": nodeId, "network": ""])
    return id
  }

  @discardableResult
  private func addTweet(_ userId: String, _ text: String, _ at: Date, parent: String? = nil, poll: Object? = nil) -> String {
    let id = newId(at)
    var tweet: Object = [
      "id": id,
      "created_at": clock.string(from: at),
      "root_id": "",
      "text": text,
      "user_id": userId,
      "username": users.first { $0["id"] as? String == userId }?["username"] ?? "",
    ]
    if let parent {
      tweet["parent_id"] = parent
      tweet["root_id"] = parent
      tweet["parent_user_id"] = tweets.first { $0["id"] as? String == parent }?["user_id"]
    }
    if let poll {
      tweet["poll"] = poll
    }
    tweets.append(tweet)
    return id
  }

  private func addNotification(_ type: String, _ actorId: String, _ tweetId: String?, _ at: Date) {
    var notification: Object = [
      "id": newId(at),
      "created_at": clock.string(from: at),
      "type": type,
      "text": "",
      "user_id": Self.ownerId,
      "actor_id": actorId,
      "is_read": false,
    ]
    if let tweetId {
      notification["tweet_id"] = tweetId
    }
    notifications.append(notification)
  }

  // Sortable like the node's ULIDs: 10 characters of time, then a counter.
  private func newId(_ at: Date = Date()) -> String {
    sequence += 1
    return encode(Int64(at.timeIntervalSince1970 * 1000), length: 10) + encode(sequence, length: 16)
  }

  private func encode(_ value: Int64, length: Int) -> String {
    var out = [Character](repeating: "0", count: length)
    var rest = UInt64(bitPattern: value)
    for i in stride(from: length - 1, through: 0, by: -1) {
      out[i] = Self.crockford[Int(rest & 31)]
      rest >>= 5
    }
    return String(out)
  }

  private func now() -> String {
    clock.string(from: Date())
  }

  private func date(_ text: String) -> Date {
    clock.date(from: text) ?? .distantPast
  }

  private func string(_ object: Object, _ key: String) -> String {
    object[key] as? String ?? ""
  }

  private func int(_ object: Object, _ key: String) -> Int {
    (object[key] as? NSNumber)?.intValue ?? 0
  }

  private func json(_ value: Any) -> String {
    guard let data = try? JSONSerialization.data(withJSONObject: value, options: [.withoutEscapingSlashes]) else {
      return failure("bad response")
    }
    return String(decoding: data, as: UTF8.self)
  }

  private func failure(_ message: String) -> String {
    "{\"code\":\(Self.failureCode),\"message\":\(jsonQuoted(message))}"
  }
}

private enum DemoFailure: Error {
  case message(String)
}
