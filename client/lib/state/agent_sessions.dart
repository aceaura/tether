import 'dart:io';

import 'package:flutter/foundation.dart';

import '../agent/models.dart';
import 'agent_controller.dart';

/// The two agent sessions a holder can run side by side: the normal one and
/// the elevated one (`<name>-admin`).
///
/// The elevated session always runs with policy auto — its process has no
/// stdin pipe, so the window cannot answer a confirm prompt — and the OS asks
/// the holder for the privilege itself; the agent never elevates on its own.
class AgentSessions extends ChangeNotifier {
  AgentSessions({required this.normal, this.elevated}) {
    normal.addListener(notifyListeners);
    elevated?.addListener(notifyListeners);
  }

  final AgentController normal;
  final AgentController? elevated;
  bool _wanted = false;
  int _tab = 0;

  bool get canElevate => elevated != null;
  bool get elevatedWanted => canElevate && _wanted;

  /// The elevated tab exists once the holder asked for it or a session ran.
  bool get elevatedActive =>
      canElevate && (_wanted || elevated!.state.status != SessionStatus.config);
  bool get anyLive => normal.live || (elevated?.live ?? false);
  bool get showRun =>
      normal.state.status != SessionStatus.config ||
      (elevated?.state.status ?? SessionStatus.config) != SessionStatus.config;
  bool get onElevatedTab => elevatedActive && _tab == 1;
  AgentController get current => onElevatedTab ? elevated! : normal;

  /// Session label the skill's dual-agent convention expects.
  String get elevatedName {
    final base = normal.state.name.trim();
    return '${base.isEmpty ? Platform.localHostname : base}-admin';
  }

  void setElevatedWanted(bool v) {
    if (!canElevate || _wanted == v) return;
    _wanted = v;
    notifyListeners();
  }

  void selectTab(int i) {
    final next = i == 1 && elevatedActive ? 1 : 0;
    if (next == _tab) return;
    _tab = next;
    notifyListeners();
  }

  /// Copies the holder's configuration onto the elevated session.
  void syncElevatedConfig() {
    final e = elevated;
    if (e == null) return;
    final s = normal.state;
    e.state.relay = s.relay;
    e.state.mode = s.mode;
    e.state.policy = 'auto';
    e.state.ttlText = s.ttlText;
    e.state.idleText = s.idleText;
    e.state.pairTtlText = s.pairTtlText;
    e.state.name = elevatedName;
  }

  Future<void> start() async {
    await normal.start();
    if (elevatedWanted && normal.state.status != SessionStatus.config) {
      syncElevatedConfig();
      await elevated!.start();
    }
    notifyListeners();
  }

  Future<void> startElevated() async {
    final e = elevated;
    if (e == null) return;
    _wanted = true;
    syncElevatedConfig();
    await e.start();
    notifyListeners();
  }

  void stop() {
    normal.stop();
    elevated?.stop();
    notifyListeners();
  }

  void backToConfig() {
    // `live` excludes stopping, so a session that is still winding down must
    // not be dragged back to the config page.
    bool settled(AgentController c) => !c.live && c.state.status != SessionStatus.stopping;
    if (!settled(normal) || (elevated != null && !settled(elevated!))) return;
    normal.backToConfig();
    elevated?.backToConfig();
    _tab = 0;
    notifyListeners();
  }

  @override
  void dispose() {
    normal.removeListener(notifyListeners);
    elevated?.removeListener(notifyListeners);
    super.dispose();
  }
}
