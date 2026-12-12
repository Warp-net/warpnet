import Foundation

public enum Media: Endpoint {
  case medias
  /// Chat attachments, stored behind the chat media routes.
  case chatMedias

  public func path() -> String {
    switch self {
    case .medias:
      "media"
    case .chatMedias:
      "warpnet/chats/media"
    }
  }

  public func queryItems() -> [URLQueryItem]? {
    nil
  }
}
