import Foundation
@testable import WarpnetTransport
import XCTest

final class DemoBindingTests: XCTestCase {
  private let owner = DemoBinding.authNodeInfo.userId

  private func makeSession(_ node: FakeBinding, storage: MemoryStorage = MemoryStorage()) -> WarpnetSession {
    let binding = DemoBinding(node: node)
    return WarpnetSession(binding: binding,
                          client: WarpnetClient(binding: binding, retryBackoffs: []),
                          store: PairingStore(storage: storage) { Data(repeating: 7, count: $0) }) { _, _ in
      XCTFail("the demo derives no device key")
      return ""
    }
  }

  private func get<T: Decodable>(_ session: WarpnetSession, _ type: T.Type, _ protocolId: String, _ body: some Encodable) async throws -> T {
    try WarpnetJSON.decode(type, from: await session.client.request(protocolId, body: WarpnetJSON.encode(body)))
  }

  func testDemoAnswersFromMemoryAndNeverTouchesTheNodeOrTheStore() async throws {
    let node = FakeBinding()
    let storage = MemoryStorage()
    let session = makeSession(node, storage: storage)

    let outcome = await session.pair(DemoBinding.authNodeInfo, rawJson: "{}")
    XCTAssertEqual(outcome, .success(DemoBinding.authNodeInfo))

    let me = try await get(session, WarpnetUser.self, ProtocolIds.PUBLIC_GET_USER, GetUserEvent(userId: owner))
    XCTAssertEqual(me.username, "demo")
    XCTAssertEqual(me.followingsCount, 2)
    let feed = try await get(session, TweetsResponse.self, ProtocolIds.PRIVATE_GET_TIMELINE, GetAllTweetsEvent(userId: owner))
    XCTAssertFalse(feed.tweets.isEmpty)
    let users = try await get(session, UsersResponse.self, ProtocolIds.PUBLIC_GET_USERS, GetAllTweetsEvent(userId: owner))
    XCTAssertEqual(users.users.count, 3)
    let notifications = try await get(session, GetNotificationsResponse.self, ProtocolIds.PRIVATE_GET_NOTIFICATIONS,
                                      GetNotificationsEvent())
    XCTAssertEqual(notifications.unreadCount, 3)
    let chats = try await get(session, GetChatsResponse.self, ProtocolIds.PRIVATE_GET_CHATS, GetAllTweetsEvent(userId: owner))
    XCTAssertEqual(chats.chats.count, 1)

    XCTAssertTrue(node.initializeCalls.isEmpty)
    XCTAssertTrue(node.connectCalls.isEmpty)
    XCTAssertTrue(node.streamCalls.isEmpty)
    XCTAssertNil(session.store.loadRawQr())
  }

  func testPostedTweetTopsTheFeedAndCountsReactions() async throws {
    let session = makeSession(FakeBinding())
    _ = await session.pair(DemoBinding.authNodeInfo, rawJson: "{}")

    let posted = try await get(session, WarpnetTweet.self, ProtocolIds.PRIVATE_POST_TWEET,
                               ["user_id": owner, "text": "first post", "root_id": ""])
    let feed = try await get(session, TweetsResponse.self, ProtocolIds.PRIVATE_GET_TIMELINE, GetAllTweetsEvent(userId: owner))
    XCTAssertEqual(feed.tweets.first?.id, posted.id)
    XCTAssertEqual(feed.tweets.first?.text, "first post")

    _ = try await session.client.request(ProtocolIds.PUBLIC_POST_REACT,
                                         body: WarpnetJSON.encode(ReactionEvent(tweetId: posted.id, userId: owner, ownerId: owner)))
    let stats = try await get(session, TweetStatsResponse.self, ProtocolIds.PUBLIC_GET_TWEET_STATS,
                              GetTweetStatsEvent(tweetId: posted.id, userId: owner))
    XCTAssertEqual(stats.reactionsCount, 1)
    XCTAssertEqual(stats.myReaction, "❤️")
  }

  func testVoicesTabIsEmpty() async throws {
    let session = makeSession(FakeBinding())
    _ = await session.pair(DemoBinding.authNodeInfo, rawJson: "{}")
    let voices = try await get(session, VoicesResponse.self, ProtocolIds.PUBLIC_GET_VOICES,
                               GetVoicesEvent(userId: owner, limit: 50, cursor: "0"))
    XCTAssertTrue(voices.voices.isEmpty)
    let found = try await get(session, SearchVoicesResponse.self, ProtocolIds.PRIVATE_GET_VOICE_SEARCH,
                              SearchVoicesEvent(query: "note", isNetwork: true))
    XCTAssertTrue(found.near.isEmpty && found.network.isEmpty)
    let status = try await get(session, VoiceStatusResponse.self, ProtocolIds.PUBLIC_GET_VOICE_STATUS, GetVoiceStatusEvent(userId: owner))
    XCTAssertNil(status.voice)
  }

  func testMessageGetsAnAnswer() async throws {
    let session = makeSession(FakeBinding())
    _ = await session.pair(DemoBinding.authNodeInfo, rawJson: "{}")
    let chat = try await get(session, GetChatsResponse.self, ProtocolIds.PRIVATE_GET_CHATS, GetAllTweetsEvent(userId: owner)).chats[0]

    _ = try await session.client.request(ProtocolIds.PUBLIC_POST_MESSAGE,
                                         body: WarpnetJSON.encode(["chat_id": chat.id, "sender_id": owner,
                                                                   "receiver_id": chat.otherUserId, "text": "hi"]))
    let messages = try await get(session, GetMessagesResponse.self, ProtocolIds.PRIVATE_GET_MESSAGES,
                                 GetMessagesEvent(ownerId: owner, chatId: chat.id))
    XCTAssertEqual(messages.messages.count, 3)
    XCTAssertEqual(messages.messages[1].text, "hi")
  }

  func testUnknownRouteFailsAndUnpairStartsTheNextDemoFresh() async throws {
    let storage = MemoryStorage()
    try PairingStore(storage: storage) { Data(repeating: 7, count: $0) }.save(rawQr: "real", memberPeerId: "NODE")
    let session = makeSession(FakeBinding(), storage: storage)
    _ = await session.pair(DemoBinding.authNodeInfo, rawJson: "{}")

    do {
      _ = try await session.client.request("/private/get/unknown/0.0.0", body: "{}")
      XCTFail("expected a protocol error")
    } catch let WarpnetError.protocolError(code, _) {
      XCTAssertEqual(code, 500)
    }
    _ = try await get(session, WarpnetTweet.self, ProtocolIds.PRIVATE_POST_TWEET, ["user_id": owner, "text": "gone", "root_id": ""])

    await session.unpair()
    XCTAssertEqual(session.store.loadRawQr(), "real")
    _ = await session.pair(DemoBinding.authNodeInfo, rawJson: "{}")
    let feed = try await get(session, TweetsResponse.self, ProtocolIds.PRIVATE_GET_TIMELINE, GetAllTweetsEvent(userId: owner))
    XCTAssertFalse(feed.tweets.contains { $0.text == "gone" })
  }

  func testOtherNetworksGoToTheNode() {
    let node = FakeBinding()
    let binding = DemoBinding(node: node)
    XCTAssertEqual(binding.initialize(privKeyHex: "k", warpNetwork: "testnet", pskHex: "", bootstrapNodes: ""), "")
    node.streamResults = ["from node"]
    XCTAssertEqual(binding.stream(protocolId: ProtocolIds.PUBLIC_GET_USER, data: "{}"), "from node")
    XCTAssertEqual(node.initializeCalls.count, 1)
  }
}
