import Foundation

public enum Notifications: Endpoint {
  case notifications(minId: String?,
                     maxId: String?,
                     types: [String]?,
                     limit: Int)
  case notification(id: String)
  case markRead(id: String)

  public func path() -> String {
    switch self {
    case .notifications:
      "notifications"
    case let .notification(id):
      "notifications/\(id)"
    case let .markRead(id):
      "notifications/\(id)/read"
    }
  }

  public func queryItems() -> [URLQueryItem]? {
    switch self {
    case let .notifications(mindId, maxId, types, limit):
      var params = makePaginationParam(sinceId: nil, maxId: maxId, mindId: mindId) ?? []
      params.append(.init(name: "limit", value: String(limit)))
      if let types {
        for type in types {
          params.append(.init(name: "exclude_types[]", value: type))
        }
      }
      return params
    case .notification, .markRead:
      return nil
    }
  }
}
