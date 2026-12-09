// Modified by Warpnet. See NOTICE.

import Env
import Models
import SwiftUI

extension View {
  @MainActor func withSafariRouter() -> some View {
    modifier(SafariRouter())
  }
}

private struct IsSelectedTabKey: EnvironmentKey {
  static let defaultValue = false
}

extension EnvironmentValues {
  var isSelectedTab: Bool {
    get { self[IsSelectedTabKey.self] }
    set { self[IsSelectedTabKey.self] = newValue }
  }
}

@MainActor
private struct SafariRouter: ViewModifier {
  @Environment(RouterPath.self) private var routerPath
  @Environment(\.isSelectedTab) private var isSelectedTab

  func body(content: Content) -> some View {
    content
      .environment(\.openURL, OpenURLAction { url in
        // Open internal URL.
        routerPath.handle(url: url)
      })
      .onOpenURL { url in
        if url.scheme == "warpnet" {
          // Every tab receives the link; only the visible one opens it.
          if isSelectedTab { _ = routerPath.handle(url: url) }
          return
        }
        // Open external URL (from warpfone://)
        let urlString = url.absoluteString.replacingOccurrences(of: AppInfo.scheme, with: "https://")
        guard let url = URL(string: urlString), url.host != nil else { return }
        _ = routerPath.handle(url: url)
      }
  }
}
