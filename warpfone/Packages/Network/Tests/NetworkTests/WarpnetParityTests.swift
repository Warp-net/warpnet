import Foundation
import Models
@testable import Network
import WarpnetTransport
import XCTest

final class WarpnetParityTests: XCTestCase {
  private let decoder: JSONDecoder = {
    let decoder = JSONDecoder()
    decoder.keyDecodingStrategy = .convertFromSnakeCase
    return decoder
  }()

  override func setUp() {
    super.setUp()
    UserDefaults.standard.removeObject(forKey: "warpnet.chats.accepted")
  }

  private func makeRouter(_ handler: @escaping ScriptedBinding.Handler) async -> (WarpnetRouter, ScriptedBinding) {
    let binding = ScriptedBinding(handler: handler)
    let session = await ScriptedNode.pairedSession(binding)
    return (WarpnetRouter(session: session), binding)
  }

  private static func standardNode(_ route: String, _ body: [String: Any]) -> String {
    switch route {
    case ProtocolIds.PUBLIC_GET_USER:
      let id = body["user_id"] as? String ?? ""
      return ScriptedNode.json(ScriptedNode.user(id, "name-\(id)"))
    case ProtocolIds.PUBLIC_GET_TWEET_STATS:
      return ScriptedNode.json(["tweet_id": body["tweet_id"] ?? "", "reactions_count": 0, "replies_count": 0])
    case ProtocolIds.PRIVATE_POST_TWEET, ProtocolIds.PUBLIC_POST_RETWEET:
      var tweet = body
      if (tweet["id"] as? String ?? "").isEmpty {
        tweet["id"] = "01NEW"
      }
      tweet["created_at"] = "2026-10-17T10:00:00Z"
      return ScriptedNode.json(tweet)
    default:
      return #"{"code":0,"message":"Accepted"}"#
    }
  }

  private func statuses(_ router: WarpnetRouter, _ endpoint: Endpoint) async throws -> [Status] {
    try await decoder.decode([Status].self, from: router.route(endpoint, method: .get).body)
  }

  // MARK: - Alt text

  func testPostSendsAltTextAlignedWithItsMedia() async throws {
    let (router, binding) = await makeRouter { Self.standardNode($0, $1) }
    let long = String(repeating: "a", count: WarpnetLimits.maxAltTextRunes + 10)
    let data = StatusData(status: "look",
                          mediaIds: ["img:k1", "img:k2", "vid:v1"],
                          mediaDescriptions: ["img:k2": "  a cat  ", "vid:v1": long])
    let status = try await decoder.decode(Status.self, from: router.route(Statuses.postStatus(json: data), method: .post).body)

    let sent = try XCTUnwrap(binding.calls(to: ProtocolIds.PRIVATE_POST_TWEET).first)
    XCTAssertEqual(sent["image_keys"] as? [String], ["k1", "k2"])
    XCTAssertEqual(sent["image_alts"] as? [String], ["", "a cat"])
    XCTAssertEqual((sent["video_alt"] as? String)?.count, WarpnetLimits.maxAltTextRunes)
    XCTAssertEqual(status.mediaAttachments.map(\.description), [nil, "a cat", String(long.prefix(WarpnetLimits.maxAltTextRunes))])

    _ = try await router.route(Statuses.postStatus(json: StatusData(status: "plain", mediaIds: ["img:k3"])), method: .post)
    let plain = try XCTUnwrap(binding.calls(to: ProtocolIds.PRIVATE_POST_TWEET).last)
    XCTAssertNil(plain["image_alts"])
    XCTAssertNil(plain["video_alt"])
  }

  func testRetweetKeepsTheAltText() async throws {
    let (router, binding) = await makeRouter { route, body in
      if route == ProtocolIds.PUBLIC_GET_TWEET {
        return ScriptedNode.json(ScriptedNode.tweet("01SRC", by: "01BOB", extra: ["image_keys": ["k1"], "image_alts": ["a dog"]]))
      }
      return Self.standardNode(route, body)
    }
    _ = try await router.route(Statuses.reblog(id: "01SRC|01BOB"), method: .post)
    let sent = try XCTUnwrap(binding.calls(to: ProtocolIds.PUBLIC_POST_RETWEET).first)
    XCTAssertEqual(sent["image_alts"] as? [String], ["a dog"])
  }

  // MARK: - Chats

  func testChatMediaGoesUpThroughTheChatRoutes() async throws {
    let (router, binding) = await makeRouter { route, body in
      switch route {
      case ProtocolIds.PRIVATE_POST_UPLOAD_CHAT_IMAGE:
        return #"{"key1":"chatimg"}"#
      case ProtocolIds.PUBLIC_POST_MESSAGE:
        var message = body
        message["id"] = "03"
        return ScriptedNode.json(message)
      default:
        return Self.standardNode(route, body)
      }
    }
    let body = try await router.upload(Media.chatMedias, mimeType: "image/png", filename: "file", data: Data([1]))
    let attachment = try decoder.decode(MediaAttachment.self, from: body)
    XCTAssertEqual(attachment.id, "img:chatimg")
    XCTAssertEqual(attachment.url?.absoluteString, "warpnet://chat-image/\(ScriptedNode.viewerId)/chatimg")
    XCTAssertTrue(binding.calls(to: ProtocolIds.PRIVATE_POST_UPLOAD_IMAGE).isEmpty)

    let sent = try await decoder.decode(Status.self, from: router.route(Chats.send(chatId: "chat1",
                                                                                   receiverId: "01BOB",
                                                                                   text: "",
                                                                                   mediaIds: ["img:still", "vid:clip"]),
                                                                        method: .post).body)
    let event = try XCTUnwrap(binding.calls(to: ProtocolIds.PUBLIC_POST_MESSAGE).first)
    XCTAssertEqual(event["image_keys"] as? [String], ["still"])
    XCTAssertEqual(event["video_key"] as? String, "clip")
    XCTAssertEqual(sent.mediaAttachments.first?.url?.absoluteString, "warpnet://chat-video/\(ScriptedNode.viewerId)/clip")
  }

  func testTooLongMessagesAndVideosNeverReachTheNode() async throws {
    let (router, binding) = await makeRouter { Self.standardNode($0, $1) }
    let text = String(repeating: "я", count: WarpnetLimits.maxMessageChars + 1)
    do {
      _ = try await router.route(Chats.send(chatId: "chat1", receiverId: "01BOB", text: text), method: .post)
      XCTFail("expected a failure")
    } catch {
      XCTAssertEqual(error as? WarpnetRoutingError, .invalidMessage("A message can be at most 5000 characters long"))
    }
    do {
      _ = try await router.route(Chats.send(chatId: "chat1", receiverId: "01BOB", text: "",
                                            mediaIds: ["img:1", "img:2", "img:3", "img:4", "img:5"]), method: .post)
      XCTFail("expected a failure")
    } catch {
      XCTAssertNotNil(error as? WarpnetRoutingError)
    }
    do {
      _ = try await router.upload(Media.medias, mimeType: "video/mp4", filename: "clip", data: Self.movie(seconds: 61))
      XCTFail("expected a failure")
    } catch {
      XCTAssertEqual(error as? WarpnetRoutingError, .invalidMedia("The video is longer than a minute"))
    }
    XCTAssertTrue(binding.calls(to: ProtocolIds.PUBLIC_POST_MESSAGE).isEmpty)
    XCTAssertTrue(binding.calls(to: ProtocolIds.PRIVATE_POST_UPLOAD_VIDEO).isEmpty)
  }

  func testChatsFromStrangersAreRequestsUntilAnswered() async throws {
    let viewer = ScriptedNode.viewerId
    let (router, binding) = await makeRouter { route, body in
      switch route {
      case ProtocolIds.PRIVATE_GET_CHATS:
        return ScriptedNode.json(["chats": [
          ["id": "chat1", "owner_id": "01STRANGER", "other_user_id": viewer, "last_message": "hi"],
          ["id": "chat2", "owner_id": viewer, "other_user_id": "01FRIEND", "last_message": "yo"],
          ["id": "chat3", "owner_id": "01QUIET", "other_user_id": viewer, "last_message": "?"],
        ], "cursor": "end"])
      case ProtocolIds.PRIVATE_GET_TRUST:
        // 01QUIET gets no answer, so it counts as familiar.
        return ScriptedNode.json(["users": ["01STRANGER": ["is_trusted": false], "01FRIEND": ["is_trusted": true]]])
      case ProtocolIds.PUBLIC_POST_MESSAGE:
        var message = body
        message["id"] = "04"
        return ScriptedNode.json(message)
      default:
        return Self.standardNode(route, body)
      }
    }
    func requests() async throws -> [Bool?] {
      try await decoder.decode([Conversation].self, from: router.route(Chats.chats(cursor: nil), method: .get).body).map(\.isRequest)
    }
    let before = try await requests()
    XCTAssertEqual(before, [true, nil, nil])
    XCTAssertEqual(binding.calls(to: ProtocolIds.PRIVATE_GET_TRUST).count, 1)

    _ = try await router.route(Chats.send(chatId: "chat1", receiverId: "01STRANGER", text: "hello"), method: .post)
    let after = try await requests()
    XCTAssertEqual(after, [nil, nil, nil])
  }

  func testOnlineStatusIsCachedForAMinute() async throws {
    let (router, binding) = await makeRouter { route, body in
      if route == ProtocolIds.PRIVATE_GET_USER_STATUS {
        return ScriptedNode.json(["user_id": body["user_id"] ?? "", "is_online": true])
      }
      return Self.standardNode(route, body)
    }
    for _ in 0 ..< 2 {
      let status = try await decoder.decode(UserOnlineStatus.self,
                                            from: router.route(Chats.onlineStatus(accountId: "01BOB"), method: .get).body)
      XCTAssertTrue(status.isOnline)
    }
    XCTAssertEqual(binding.calls(to: ProtocolIds.PRIVATE_GET_USER_STATUS).count, 1)
    XCTAssertEqual(binding.calls(to: ProtocolIds.PRIVATE_GET_USER_STATUS).first?["user_id"] as? String, "01BOB")
  }

  // MARK: - Notifications, filters, profile

  func testOneNotificationIsFetchedAndMarkedRead() async throws {
    let (router, binding) = await makeRouter { route, body in
      switch route {
      case ProtocolIds.PRIVATE_GET_NOTIFICATION:
        return ScriptedNode.json(["id": body["notification_id"] ?? "", "type": "message", "actor_id": "01STRANGER",
                                  "created_at": "2026-10-17T08:00:00Z", "text": ""])
      case ProtocolIds.PRIVATE_GET_TRUST:
        return ScriptedNode.json(["users": ["01STRANGER": ["is_trusted": false]]])
      default:
        return Self.standardNode(route, body)
      }
    }
    let notification = try await decoder.decode(Models.Notification.self,
                                                from: router.route(Notifications.notification(id: "n1"), method: .get).body)
    XCTAssertEqual(notification.id, "n1")
    XCTAssertEqual(notification.account.id, "01STRANGER")
    XCTAssertEqual(notification.isFromUnfamiliar, true)

    _ = try await router.route(Notifications.markRead(id: "n1"), method: .post)
    XCTAssertEqual(binding.calls(to: ProtocolIds.PRIVATE_POST_NOTIFICATION_READ).first?["notification_id"] as? String, "n1")
  }

  func testKeywordIsEditedInPlace() async throws {
    let (router, binding) = await makeRouter { route, body in
      if route == ProtocolIds.PRIVATE_POST_SETTINGS_FILTER_KEYWORD_UPDATE {
        return ScriptedNode.json(["id": body["keyword_id"] ?? "", "keyword": body["keyword"] ?? "", "whole_word": true])
      }
      return Self.standardNode(route, body)
    }
    let body = try await router.route(ServerFilters.updateKeyword(id: "kw1", keyword: "spoiler", wholeWord: true), method: .put).body
    let keyword = try decoder.decode(ServerFilter.Keyword.self, from: body)
    XCTAssertEqual(keyword.keyword, "spoiler")
    let sent = try XCTUnwrap(binding.calls(to: ProtocolIds.PRIVATE_POST_SETTINGS_FILTER_KEYWORD_UPDATE).first)
    XCTAssertEqual(sent["keyword_id"] as? String, "kw1")
    XCTAssertEqual(sent["user_id"] as? String, ScriptedNode.viewerId)
    XCTAssertEqual(sent["whole_word"] as? Bool, true)
    XCTAssertTrue(binding.calls(to: ProtocolIds.PRIVATE_DELETE_SETTINGS_FILTER_KEYWORD).isEmpty)
  }

  func testBirthdateGoesWithTheProfile() async throws {
    let (router, binding) = await makeRouter { route, body in
      if route == ProtocolIds.PRIVATE_POST_USER {
        var user = ScriptedNode.user(ScriptedNode.viewerId, "Me")
        user["birthdate"] = body["birthdate"] ?? ""
        return ScriptedNode.json(user)
      }
      return Self.standardNode(route, body)
    }
    let data = UpdateCredentialsData(displayName: "Me", note: "", website: "", birthdate: "1990-02-03")
    _ = try await router.route(Accounts.updateCredentials(json: data), method: .patch)
    XCTAssertEqual(binding.calls(to: ProtocolIds.PRIVATE_POST_USER).first?["birthdate"] as? String, "1990-02-03")

    _ = try await router.route(Accounts.updateCredentials(json: UpdateCredentialsData(displayName: "Me", note: "", website: "")),
                               method: .patch)
    XCTAssertNil(binding.calls(to: ProtocolIds.PRIVATE_POST_USER).last?["birthdate"])
  }

  // MARK: - Trust and replies

  func testUntrustedAuthorsAreFlaggedFromOneBatch() async throws {
    let timeline = [
      ScriptedNode.tweet("03", by: "01STRANGER", extra: ["image_keys": ["k"]]),
      ScriptedNode.tweet("02", by: "01FRIEND"),
      ScriptedNode.tweet("01", by: ScriptedNode.viewerId),
      ScriptedNode.tweet("00", by: "zuck@threads.net", extra: ["network": "threads"]),
    ]
    let (router, binding) = await makeRouter { route, body in
      switch route {
      case ProtocolIds.PRIVATE_GET_TIMELINE:
        return ScriptedNode.json(["tweets": timeline, "cursor": "end"])
      case ProtocolIds.PRIVATE_GET_TRUST:
        return ScriptedNode.json(["users": ["01STRANGER": ["is_trusted": false], "01FRIEND": ["is_trusted": true]]])
      default:
        return Self.standardNode(route, body)
      }
    }
    let home = try await statuses(router, Timelines.home(sinceId: nil, maxId: nil, minId: nil))
    XCTAssertEqual(home.map(\.isFromUnfamiliar), [true, nil, nil, nil])
    XCTAssertEqual(home.map(\.acceptsReplies), [true, true, true, false])
    let asked = try XCTUnwrap(binding.calls(to: ProtocolIds.PRIVATE_GET_TRUST).first?["user_ids"] as? [String])
    XCTAssertEqual(Set(asked), ["01STRANGER", "01FRIEND", "zuck@threads.net"])
    XCTAssertEqual(binding.calls(to: ProtocolIds.PRIVATE_GET_TRUST).count, 1)
  }

  // MARK: - Home timeline

  func testHomeMergesFollowedBridgedAccountsByTime() async throws {
    let viewer = ScriptedNode.viewerId
    let local = Locked([
      ScriptedNode.tweet("L3", by: "01ANN", createdAt: "2026-10-17T10:03:00Z"),
      ScriptedNode.tweet("ECHO", by: viewer, createdAt: "2026-10-17T10:02:30Z",
                         extra: ["retweeted_by": "carol@mastodon.social"]),
      ScriptedNode.tweet("L1", by: "01ANN", createdAt: "2026-10-17T10:01:00Z"),
    ])
    let (router, binding) = await makeRouter { route, body in
      switch route {
      case ProtocolIds.PUBLIC_GET_FOLLOWINGS:
        return ScriptedNode.json(["followings": ["01ANN", "bob@mastodon.social", "zed@threads.net", "eve@mastodon.social"],
                                  "cursor": "end"])
      case ProtocolIds.PRIVATE_GET_SETTINGS_BLOCKS:
        return ScriptedNode.json(["ids": ["eve@mastodon.social"], "cursor": "end"])
      case ProtocolIds.PRIVATE_GET_TIMELINE:
        return ScriptedNode.json(["tweets": local.value, "cursor": "end"])
      case ProtocolIds.PUBLIC_GET_TWEETS:
        switch body["user_id"] as? String {
        case "bob@mastodon.social":
          return ScriptedNode.json(["tweets": [
            ScriptedNode.tweet("B4", by: "bob@mastodon.social", createdAt: "2026-10-17T10:04:00Z"),
            ScriptedNode.tweet("B2", by: "bob@mastodon.social", createdAt: "2026-10-17T10:02:00Z"),
          ], "cursor": "end"])
        case "zed@threads.net":
          return ScriptedNode.json(["tweets": [
            ScriptedNode.tweet("Z5", by: "zed@threads.net", createdAt: "2026-10-17T10:05:00Z"),
          ], "cursor": "end"])
        default:
          return ScriptedNode.json(["tweets": [], "cursor": "end"])
        }
      default:
        return Self.standardNode(route, body)
      }
    }
    let first = try await statuses(router, Timelines.home(sinceId: nil, maxId: nil, minId: nil))
    XCTAssertEqual(first.map(\.id), ["Z5|zed@threads.net", "B4|bob@mastodon.social", "L3|01ANN", "B2|bob@mastodon.social", "L1|01ANN"])
    XCTAssertEqual(Set(binding.calls(to: ProtocolIds.PUBLIC_GET_TWEETS).compactMap { $0["user_id"] as? String }),
                   ["bob@mastodon.social", "zed@threads.net"])

    let next = try await statuses(router, Timelines.home(sinceId: nil, maxId: "L1|01ANN", minId: nil))
    XCTAssertTrue(next.isEmpty)

    local.value.insert(ScriptedNode.tweet("L6", by: "01ANN", createdAt: "2026-10-17T10:06:00Z"), at: 0)
    let bridgedFetches = binding.calls(to: ProtocolIds.PUBLIC_GET_TWEETS).count
    let newer = try await statuses(router, Timelines.home(sinceId: nil, maxId: nil, minId: "Z5|zed@threads.net"))
    XCTAssertEqual(newer.map(\.id), ["L6|01ANN"])
    XCTAssertEqual(binding.calls(to: ProtocolIds.PUBLIC_GET_TWEETS).count, bridgedFetches)
    let none = try await statuses(router, Timelines.home(sinceId: nil, maxId: nil, minId: "L6|01ANN"))
    XCTAssertTrue(none.isEmpty)
  }

  func testSlowSourceSitsOutThePageButKeepsFilling() async throws {
    let fast = WarpnetTimelineMerger.Source(id: "", isLocal: true) { _ in
      WarpnetRepository.Page(tweets: [WarpnetTweet(id: "F1", createdAt: "2026-10-17T10:01:00Z", text: "", userId: "A", username: ""),
                                      WarpnetTweet(id: "F0", createdAt: "2026-10-17T10:00:00Z", text: "", userId: "A", username: "")],
                             cursor: "end")
    }
    let slow = WarpnetTimelineMerger.Source(id: "bob@mastodon.social", isLocal: false) { _ in
      try await Task.sleep(for: .milliseconds(300))
      return WarpnetRepository.Page(tweets: [WarpnetTweet(id: "S9", createdAt: "2026-10-17T09:00:00Z", text: "",
                                                          userId: "bob@mastodon.social", username: "")],
                                    cursor: "end")
    }
    let merger = WarpnetTimelineMerger(pageSize: 5, primeTimeout: .milliseconds(50))
    await merger.reset([fast, slow])
    let first = await merger.nextPage()
    XCTAssertEqual(first.map(\.id), ["F1", "F0"])
    try await Task.sleep(for: .milliseconds(600))
    let second = await merger.nextPage()
    XCTAssertEqual(second.map(\.id), ["S9"])
  }

  // MARK: - Search and media

  func testNostrKeysAreLookedUpAsGatewayHandles() {
    let npub = "npub1" + String(repeating: "q", count: 58)
    XCTAssertEqual(WarpnetRouter.fediverseHandle(npub), "\(npub)@nostr.com")
    XCTAssertEqual(WarpnetRouter.fediverseHandle("nostr:" + npub.uppercased()), "\(npub)@nostr.com")
    XCTAssertNil(WarpnetRouter.fediverseHandle("npub1short"))
  }

  func testVideoProbeReadsTheLongestDeclaredDuration() {
    XCTAssertEqual(WarpnetVideoProbe.duration(of: Self.movie(seconds: 61)), 61)
    XCTAssertEqual(WarpnetVideoProbe.duration(of: Self.movie(seconds: 30, trackSeconds: 45)), 45)
    XCTAssertNil(WarpnetVideoProbe.duration(of: Data([0, 0, 0, 9, 1, 2])))
  }

  /// ftyp + moov(mvhd v0, trak/mdia/mdhd v1).
  static func movie(seconds: UInt32, trackSeconds: UInt64? = nil) -> Data {
    func box(_ type: String, _ payload: Data) -> Data {
      var data = Data()
      data.append(contentsOf: withUnsafeBytes(of: UInt32(payload.count + 8).bigEndian, Array.init))
      data.append(contentsOf: Array(type.utf8))
      return data + payload
    }
    func u32(_ value: UInt32) -> Data { Data(withUnsafeBytes(of: value.bigEndian, Array.init)) }
    func u64(_ value: UInt64) -> Data { Data(withUnsafeBytes(of: value.bigEndian, Array.init)) }
    let mvhd = box("mvhd", Data([0, 0, 0, 0]) + u32(0) + u32(0) + u32(1000) + u32(seconds * 1000) + Data(count: 80))
    var moov = mvhd
    if let trackSeconds {
      let mdhd = box("mdhd", Data([1, 0, 0, 0]) + u64(0) + u64(0) + u32(600) + u64(trackSeconds * 600) + Data(count: 4))
      moov += box("trak", box("mdia", mdhd))
    }
    return box("ftyp", Data("isom".utf8) + u32(0)) + box("moov", moov) + box("mdat", Data(count: 16))
  }
}

final class Locked<Value>: @unchecked Sendable {
  private let lock = NSLock()
  private var stored: Value

  init(_ value: Value) {
    stored = value
  }

  var value: Value {
    get {
      lock.lock()
      defer { lock.unlock() }
      return stored
    }
    set {
      lock.lock()
      stored = newValue
      lock.unlock()
    }
  }
}
