public enum WarpnetLimits {
  public static let maxTweetBytes = 2048
  public static let minPollOptions = 2
  public static let maxPollOptions = 4
  public static let maxPollOptionChars = 25
  public static let maxImagesPerTweet = 4
  public static let maxVideoBytes = 36 * 1024 * 1024
  public static let maxVideoSeconds = 60.5
  public static let maxMessageChars = 5000
  public static let maxImagesPerMessage = 4
  public static let maxAttachedVoices = 10
  public static let maxVoiceBytes = 36 << 20
  public static let firstSoundPartBytes: Int64 = 256 << 10
  public static let nextSoundPartBytes: Int64 = 2 << 20
  public static let maxReportReasonRunes = 256
  public static let acceptedVideoMimeTypes: Set<String> = [
    "video/mp4",
    "video/quicktime",
    "video/x-m4v",
  ]
}
