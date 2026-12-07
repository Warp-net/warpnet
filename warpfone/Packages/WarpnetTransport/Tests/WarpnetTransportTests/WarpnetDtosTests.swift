import Foundation
@testable import WarpnetTransport
import XCTest

final class WarpnetDtosTests: XCTestCase {
  func testTweetDecodesWithMissingAndNullFields() throws {
    let tweet = try WarpnetJSON.decode(WarpnetTweet.self, from: #"{"id":"t1","text":"hi","user_id":"u1","username":"alice","created_at":"2026-10-17T08:00:00Z","image_keys":null}"#)
    XCTAssertEqual(tweet.id, "t1")
    XCTAssertEqual(tweet.rootId, "")
    XCTAssertNil(tweet.parentId)
    XCTAssertNil(tweet.imageKeys)
    XCTAssertFalse(tweet.pinned)
    XCTAssertEqual(tweet.createdAt, "2026-10-17T08:00:00Z")
  }

  func testDraftTweetLeavesTimestampsOut() throws {
    let draft = WarpnetTweet(id: "", rootId: "r1", text: "reply", userId: "u1", username: "alice")
    let json = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(WarpnetJSON.encode(draft).utf8)) as? [String: Any])
    XCTAssertNil(json["created_at"])
    XCTAssertNil(json["parent_id"])
    XCTAssertEqual(json["root_id"] as? String, "r1")
    XCTAssertEqual(json["user_id"] as? String, "u1")
  }

  func testPagesTolerateNullLists() throws {
    let users = try WarpnetJSON.decode(UsersResponse.self, from: #"{"users":null,"cursor":"end"}"#)
    XCTAssertTrue(users.users.isEmpty)
    XCTAssertEqual(users.cursor, "end")
    let tweets = try WarpnetJSON.decode(TweetsResponse.self, from: "{}")
    XCTAssertTrue(tweets.tweets.isEmpty)
  }

  func testCountersReadTheWireNames() throws {
    let reactions = try WarpnetJSON.decode(ReactionsCountResponse.self, from: #"{"count":3,"reactions":{"❤️":2,"🔥":1}}"#)
    XCTAssertEqual(reactions.reactionsCount, 3)
    XCTAssertEqual(reactions.reactions["🔥"], 1)
    let stats = try WarpnetJSON.decode(TweetStatsResponse.self, from: #"{"tweet_id":"t","reactions_count":5,"replies_count":2,"views_count":9,"my_reaction":"❤️"}"#)
    XCTAssertEqual(stats.reactionsCount, 5)
    XCTAssertEqual(stats.repliesCount, 2)
    XCTAssertEqual(stats.viewsCount, 9)
    XCTAssertEqual(stats.retweetsCount, 0)
    XCTAssertEqual(stats.myReaction, "❤️")
  }

  func testUserDecodesTheOfflineFlag() throws {
    let user = try WarpnetJSON.decode(WarpnetUser.self, from: #"{"id":"u","username":"bob","isOffline":true,"followers_count":7,"locked":true}"#)
    XCTAssertTrue(user.isOffline)
    XCTAssertTrue(user.locked)
    XCTAssertEqual(user.followersCount, 7)
    XCTAssertNil(user.avatarKey)
  }

  func testUserIsBridgedWhenFromAForeignNetwork() {
    XCTAssertFalse(WarpnetUser(id: "01J", username: "a", network: "testnet").isBridged)
    XCTAssertTrue(WarpnetUser(id: "01J", username: "a", network: "bluesky").isBridged)
    XCTAssertTrue(WarpnetUser(id: "bob@mastodon.social", username: "bob").isBridged)
    XCTAssertFalse(WarpnetUser(id: "01J", username: "a").isBridged)
  }

  func testFollowEventUsesTheNodeFieldNames() throws {
    let json = try WarpnetJSON.encode(NewFollowEvent(followerId: "a", followeeId: "b"))
    let object = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(json.utf8)) as? [String: String])
    XCTAssertEqual(object, ["follower_id": "a", "following_id": "b"])
  }

  func testEncodingKeepsSlashesReadable() throws {
    let json = try WarpnetJSON.encode(GetUserEvent(userId: "ap:https://x.social/users/a"))
    XCTAssertTrue(json.contains("https://x.social/users/a"))
  }

  func testUploadKeysSkipBlanks() throws {
    let response = try WarpnetJSON.decode(UploadImageResponse.self, from: #"{"key1":"k1","key2":"","key3":"k3"}"#)
    XCTAssertEqual(response.keys, ["k1", "k3"])
  }

  func testDecodeFailureIsASerializationError() {
    XCTAssertThrowsError(try WarpnetJSON.decode(WarpnetUser.self, from: "not json")) {
      guard case .serializationError = $0 as? WarpnetError else { return XCTFail("got \($0)") }
    }
  }

  func testTweetCarriesAltTextOnlyWhenSet() throws {
    let tweet = try WarpnetJSON.decode(WarpnetTweet.self,
                                       from: #"{"id":"t1","image_keys":["a","b"],"image_alts":["","a cat"],"video_key":"v","video_alt":"clip"}"#)
    XCTAssertEqual(tweet.imageAlts, ["", "a cat"])
    XCTAssertEqual(tweet.videoAlt, "clip")
    let draft = WarpnetTweet(id: "", text: "hi", userId: "u1", username: "alice", imageKeys: ["a"])
    let json = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(WarpnetJSON.encode(draft).utf8)) as? [String: Any])
    XCTAssertNil(json["image_alts"])
    XCTAssertNil(json["video_alt"])
  }

  func testTrustAndStatusReadTheNodeAnswers() throws {
    let trust = try WarpnetJSON.decode(GetTrustResponse.self,
                                       from: #"{"users":{"u1":{"is_trusted":true,"score":0.5,"vouchers":2},"u2":{"is_trusted":false}}}"#)
    XCTAssertEqual(trust.users.mapValues(\.isTrusted), ["u1": true, "u2": false])
    XCTAssertTrue(try WarpnetJSON.decode(GetTrustResponse.self, from: "{}").users.isEmpty)
    let status = try WarpnetJSON.decode(UserStatusResponse.self, from: #"{"user_id":"u1","is_online":true}"#)
    XCTAssertTrue(status.isOnline)
    XCTAssertNil(status.lastSeen)
    let event = try WarpnetJSON.encode(GetTrustEvent(userIds: ["u1", "u2"]))
    XCTAssertEqual(try XCTUnwrap(JSONSerialization.jsonObject(with: Data(event.utf8)) as? [String: [String]]), ["user_ids": ["u1", "u2"]])
  }

  func testMessageAndProfileEventsSendOnlyWhatIsSet() throws {
    let plain = try WarpnetJSON.encode(NewMessageEvent(chatId: "c", senderId: "a", receiverId: "b", text: "hi"))
    XCTAssertFalse(plain.contains("image_keys"))
    XCTAssertFalse(plain.contains("video_key"))
    let media = try WarpnetJSON.encode(NewMessageEvent(chatId: "c", senderId: "a", receiverId: "b", text: "",
                                                       imageKeys: ["still"], videoKey: "clip"))
    let object = try XCTUnwrap(JSONSerialization.jsonObject(with: Data(media.utf8)) as? [String: Any])
    XCTAssertEqual(object["image_keys"] as? [String], ["still"])
    XCTAssertEqual(object["video_key"] as? String, "clip")
    XCTAssertTrue(try WarpnetJSON.encode(UpdateProfileEvent(birthdate: "1990-02-03")).contains(#""birthdate":"1990-02-03""#))
    XCTAssertFalse(try WarpnetJSON.encode(UpdateProfileEvent(bio: "x")).contains("birthdate"))
  }

  func testVideoIsDecodedFromTheRawResponse() {
    let video = Data((0 ..< 1000).map { UInt8($0 % 256) })
    let raw = Data(#"{"file":"data:video/mp4;base64,\#(video.base64EncodedString())","size":1}"#.utf8)
    XCTAssertEqual(GetVideoResponse.video(from: raw), video)
    XCTAssertNil(GetVideoResponse.video(from: Data(#"{"file":"","size":0}"#.utf8)))
    XCTAssertNil(GetVideoResponse.video(from: Data(#"{"file":""}"#.utf8)))
    XCTAssertNil(GetVideoResponse.video(from: Data(#"{"code":5000,"message":"boom"}"#.utf8)))
    XCTAssertNil(GetVideoResponse.video(from: Data(#"{"file":"data:video/mp4;base64,@@@@"}"#.utf8)))
  }
}
