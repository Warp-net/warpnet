// Modified by Warpnet. See NOTICE.

import Account
import AppAccount
import AVFoundation
import DesignSystem
import Env
import MediaUI
import Network
import StatusKit
import SwiftUI
import Timeline
import UserNotifications

@main
struct WarpnetApp: App {
  @UIApplicationDelegateAdaptor private var appDelegate: AppDelegate

  @Environment(\.scenePhase) var scenePhase
  @Environment(\.openWindow) var openWindow

  @State var appAccountsManager = AppAccountsManager.shared
  @State var currentInstance = CurrentInstance.shared
  @State var currentAccount = CurrentAccount.shared
  @State var userPreferences = UserPreferences.shared
  @State var pairing = PairingModel.shared
  @State var watcher = StreamWatcher.shared
  @State var quickLook = QuickLook.shared
  @State var theme = Theme.shared
  @State var voicePlayer = VoicePlayer.shared
  
  @State var selectedTab: Tab = .timeline
  @State var appRouterPath = RouterPath()

  var body: some Scene {
    appScene
    otherScenes
  }

  func setNewClientsInEnv(client: Client) {
    WarpnetDataLoader.shared.setClient(client)
    WarpnetVideoLoader.shared.setClient(client)
    VoicePlayer.shared.setClient(client)
    VoiceCopier.shared.setClient(client)
    currentAccount.setClient(client: client)
    currentInstance.setClient(client: client)
    if client.isAuth {
      BackgroundRefresh.requestAuthorization()
    }
    Task {
      await currentInstance.fetchCurrentInstance()
      watcher.setClient(client: client)
      watcher.watch()
    }
  }

  func handleScenePhase(scenePhase: ScenePhase) {
    switch scenePhase {
    case .background:
      watcher.stopWatching()
      BackgroundRefresh.schedule()
      if !VoicePlayer.shared.isPlaying {
        Task {
          await pairing.pause()
        }
      }
    case .active:
      ScreenCaptureGuard.protectWindows()
      Task {
        await pairing.resume()
        watcher.watch()
      }
    default:
      break
    }
  }
}

class AppDelegate: NSObject, UIApplicationDelegate, UNUserNotificationCenterDelegate {
  func application(_: UIApplication,
                   didFinishLaunchingWithOptions _: [UIApplication.LaunchOptionsKey: Any]? = nil) -> Bool
  {
    try? AVAudioSession.sharedInstance().setCategory(.ambient, options: .mixWithOthers)
    try? AVAudioSession.sharedInstance().setActive(true)
    WarpnetDataLoader.install()
    WarpnetVideoLoader.install()
    BackgroundRefresh.register()
    VoicePlayer.shared.onPlayingChanged = { isPlaying in
      guard UIApplication.shared.applicationState == .background else { return }
      Task {
        if isPlaying {
          await PairingModel.shared.resume()
        } else {
          await PairingModel.shared.pause()
        }
      }
    }
    UNUserNotificationCenter.current().delegate = self
    return true
  }

  nonisolated func userNotificationCenter(_: UNUserNotificationCenter,
                                          didReceive response: UNNotificationResponse,
                                          withCompletionHandler completionHandler: @escaping () -> Void)
  {
    let id = response.notification.request.identifier
    Task { @MainActor in
      StreamWatcher.shared.openedPushId = id
    }
    completionHandler()
  }

  func application(_: UIApplication, configurationForConnecting connectingSceneSession: UISceneSession, options _: UIScene.ConnectionOptions) -> UISceneConfiguration {
    let configuration = UISceneConfiguration(name: nil, sessionRole: connectingSceneSession.role)
    if connectingSceneSession.role == .windowApplication {
      configuration.delegateClass = SceneDelegate.self
    }
    return configuration
  }
}
