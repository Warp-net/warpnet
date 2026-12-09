import Foundation

public struct Notification: Decodable, Identifiable, Equatable {
  public enum NotificationType: String, CaseIterable {
    case follow, mention, reblog, favourite, message, moderation
    case newUser = "new_user"
    case orderLimit = "order_limit"
  }

  public let id: String
  public let type: String
  public let createdAt: ServerDate
  public let account: Account
  public let status: Status?
  public let text: String?
  /// A message from someone outside the trust circle, in no accepted chat.
  public var isFromUnfamiliar: Bool?

  public var supportedType: NotificationType? {
    .init(rawValue: type)
  }

  public static func placeholder() -> Notification {
    .init(id: UUID().uuidString,
          type: NotificationType.favourite.rawValue,
          createdAt: ServerDate(),
          account: .placeholder(),
          status: .placeholder(),
          text: nil)
  }
}

extension Notification: Sendable {}
extension Notification.NotificationType: Sendable {}
