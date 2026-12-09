import Foundation

public enum Chats: Endpoint {
  case chats(cursor: String?)
  case messages(chatId: String)
  /// `accept: false` opens a message request without moving it to the chats.
  case open(accountId: String, accept: Bool = true)
  /// `mediaIds` come from `Media.chatMedias`; with a video, an image is its still frame.
  case send(chatId: String, receiverId: String, text: String, mediaIds: [String] = [])
  case onlineStatus(accountId: String)
  case delete(chatId: String)
  case deleteMessage(chatId: String, messageId: String)

  public func path() -> String {
    switch self {
    case .chats, .open:
      "warpnet/chats"
    case let .messages(chatId), let .delete(chatId), let .send(chatId, _, _, _):
      "warpnet/chats/\(chatId)"
    case let .onlineStatus(accountId):
      "warpnet/users/\(accountId)/status"
    case let .deleteMessage(chatId, messageId):
      "warpnet/chats/\(chatId)/\(messageId)"
    }
  }

  public func queryItems() -> [URLQueryItem]? {
    nil
  }
}
