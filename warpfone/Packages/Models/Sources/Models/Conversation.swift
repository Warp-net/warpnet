// Modified by Warpnet. See NOTICE.

import Foundation

public struct Conversation: Identifiable, Decodable, Hashable, Equatable {
  public let id: String
  public let unread: Bool
  public let lastStatus: Status?
  public let accounts: [Account]
  /// A chat from someone outside the trust circle that the owner neither started nor answered.
  public var isRequest: Bool?

  public init(id: String, unread: Bool, lastStatus: Status? = nil, accounts: [Account], isRequest: Bool? = nil) {
    self.id = id
    self.unread = unread
    self.lastStatus = lastStatus
    self.accounts = accounts
    self.isRequest = isRequest
  }

  public static func placeholder() -> Conversation {
    .init(id: UUID().uuidString, unread: false, lastStatus: .placeholder(), accounts: [.placeholder()])
  }

  public static func placeholders() -> [Conversation] {
    [.placeholder(), .placeholder(), .placeholder(), .placeholder(), .placeholder(),
     .placeholder(), .placeholder(), .placeholder(), .placeholder(), .placeholder()]
  }
}

extension Conversation: Sendable {}

public struct UserOnlineStatus: Decodable, Sendable {
  public let isOnline: Bool
}
