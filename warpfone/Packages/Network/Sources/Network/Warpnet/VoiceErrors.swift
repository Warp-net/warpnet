import WarpnetTransport

public enum VoiceError: Error, Equatable {
  case tooLarge
  case damaged
}

public enum VoiceFailure: Equatable, Sendable {
  case tooLarge
  case noNode
  case explained(String)
  case unknown

  private static let nodeTexts: Set<String> = [
    "This voice message is already in your voices",
    "Less than 1 GB of free disk space is left, the voice message was not added",
    "The voice message is too large: 36 MB is the maximum",
    "Only mp3 files can be added",
    "The voice message needs a title",
    "The album needs a name",
    "The search text is too long",
  ]

  public init(_ error: Error) {
    switch error {
    case VoiceError.tooLarge:
      self = .tooLarge
    case WarpnetError.notConnected, WarpnetError.notInitialised, WarpnetError.transportFailure:
      self = .noNode
    case let WarpnetError.protocolError(_, message) where Self.nodeTexts.contains(message):
      self = .explained(message)
    default:
      self = .unknown
    }
  }
}

extension Error {
  func isFromNode(_ text: String) -> Bool {
    guard case let .protocolError(_, message) = self as? WarpnetError else { return false }
    return message == text
  }
}
