import UIKit

@MainActor
enum ScreenCaptureGuard {
  private static let forbiddenKey = "warpnet.screen-capture.forbidden"
  private static let fieldTag = 0x5C4E

  static func setForbidden(_ isForbidden: Bool) {
    UserDefaults.standard.set(isForbidden, forKey: forbiddenKey)
    protectWindows()
  }

  static func protectWindows() {
    #if !targetEnvironment(macCatalyst)
    guard UserDefaults.standard.bool(forKey: forbiddenKey) else { return }
    for case let scene as UIWindowScene in UIApplication.shared.connectedScenes {
      scene.windows.forEach(protect)
    }
    #endif
  }

  private static func protect(_ window: UIWindow) {
    guard window.viewWithTag(fieldTag) == nil, let superlayer = window.layer.superlayer else { return }
    let field = UITextField()
    field.isSecureTextEntry = true
    field.isUserInteractionEnabled = false
    field.tag = fieldTag
    window.addSubview(field)
    superlayer.addSublayer(field.layer)
    field.layer.sublayers?.last?.addSublayer(window.layer)
  }
}
