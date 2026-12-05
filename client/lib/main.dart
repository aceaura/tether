import 'dart:io';

import 'package:flutter/services.dart';
import 'package:material_ui/material_ui.dart';
import 'package:path/path.dart' as p;

import 'agent/elevated_host.dart';
import 'agent/models.dart';
import 'services/elevation.dart';
import 'services/single_instance.dart';
import 'services/tray_service.dart';
import 'services/window_service.dart';
import 'state/agent_controller.dart';
import 'state/agent_sessions.dart';
import 'state/controller_controller.dart';
import 'state/state_mirror.dart';
import 'theme.dart';
import 'ui/config_view.dart';
import 'ui/controller_config_view.dart';
import 'ui/controller_run_view.dart';
import 'ui/role_view.dart';
import 'ui/run_view.dart';
import 'ui/title_bar.dart';
import 'ui/toast.dart';

Future<void> main() async {
  WidgetsFlutterBinding.ensureInitialized();
  final agent = AgentController();
  final elevated = AgentController(
    host: ElevatedHost(p.join(tetherHome(), 'elevated')),
    mirror: StateMirror(tetherHome(), prefix: 'ui-elevated'),
    elevated: true,
  );
  final sessions = AgentSessions(normal: agent, elevated: elevated);
  agent.state.elevated = await probeElevated();
  final side = ControllerController();
  final window = WindowService();
  final role = ValueNotifier<ClientRole?>(agent.autoStart ? ClientRole.agent : null);

  final primary = await SingleInstance.acquire(onShow: window.show);
  if (!primary) {
    agent.dispose();
    elevated.dispose();
    side.dispose();
    exit(0);
  }

  final tray = TrayService(
    agent: agent,
    sessions: sessions,
    side: side,
    onShow: window.show,
    onCopyPair: () {
      final code = sessions.current.state.pairCode;
      if (code.isNotEmpty) Clipboard.setData(ClipboardData(text: code));
    },
    onCopySkill: side.copySkillText,
    onQuit: () async {
      if (role.value == ClientRole.controller) {
        await side.disconnect();
      } else {
        sessions.stop();
      }
      await Future<void>.delayed(const Duration(milliseconds: 400));
      exit(0);
    },
  );
  role.addListener(() => tray.setRole(role.value));

  Future<void> handleClose() async {
    if (tray.degraded) {
      window.minimize();
      return;
    }
    final live = role.value == ClientRole.controller ? side.live : sessions.anyLive;
    if (live) {
      window.hide();
      return;
    }
    if (role.value == ClientRole.controller) {
      await side.disconnect();
    } else {
      sessions.stop();
    }
    exit(0);
  }

  await window.init();
  await tray.init();
  tray.setRole(role.value);
  if (tray.degraded) {
    agent.note(LogTag.warn, 'no tray on this platform — closing the window minimizes it');
  }

  runApp(TetherApp(
    controller: agent,
    sessions: sessions,
    side: side,
    role: role,
    onClose: handleClose,
    onMinimize: window.minimize,
    onMaximize: window.toggleMaximize,
  ));

  WidgetsBinding.instance.addPostFrameCallback((_) {
    window.attachClose(handleClose);
    if (agent.autoStart) sessions.start();
  });
}

class TetherApp extends StatelessWidget {
  TetherApp({
    super.key,
    required this.controller,
    AgentSessions? sessions,
    this.side,
    this.role,
    this.onClose,
    this.onMinimize,
    this.onMaximize,
  }) : sessions = sessions ?? AgentSessions(normal: controller);

  final AgentController controller;
  final AgentSessions sessions;
  final ControllerController? side;

  /// null while the role picker is showing; absent entirely for agent-only
  /// embeds (tests, unattended runs).
  final ValueNotifier<ClientRole?>? role;
  final VoidCallback? onClose;
  final VoidCallback? onMinimize;
  final VoidCallback? onMaximize;

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: 'Tether Desktop',
      debugShowCheckedModeBanner: false,
      theme: buildTheme(),
      home: Scaffold(body: _shell()),
    );
  }

  Widget _shell() {
    final r = role;
    if (r == null || side == null) return _stack(_agentToast());
    return ValueListenableBuilder<ClientRole?>(
      valueListenable: r,
      builder: (context, picked, _) =>
          _stack(picked == ClientRole.controller ? _controllerToast() : _agentToast()),
    );
  }

  Widget _stack(Widget toast) => Stack(
        children: [
          Column(
            children: [
              TitleBar(
                onClose: onClose ?? () {},
                onMinimize: onMinimize ?? () {},
                onMaximize: onMaximize ?? () {},
              ),
              Expanded(child: _body()),
            ],
          ),
          Positioned(right: 16, bottom: 16, child: toast),
        ],
      );

  Widget _agentToast() {
    final c = sessions.normal;
    return ErrorToast(
      source: c,
      error: () => c.configError,
      clear: () => c.configError = null,
    );
  }

  Widget _controllerToast() {
    final c = side!;
    return ErrorToast(
      source: c,
      error: () => c.configError,
      clear: () => c.configError = null,
    );
  }

  Widget _body() {
    final r = role;
    if (r == null || side == null) return _agentBody();
    return ValueListenableBuilder<ClientRole?>(
      valueListenable: r,
      builder: (context, picked, _) {
        if (picked == null) return RoleView(onPick: (v) => r.value = v);
        if (picked == ClientRole.controller) return _controllerBody();
        return _agentBody();
      },
    );
  }

  Widget _agentBody() => ListenableBuilder(
        listenable: sessions,
        builder: (context, _) {
          return sessions.showRun
              ? RunView(sessions: sessions)
              : ConfigView(sessions: sessions, onSwitchRole: role == null ? null : () => role!.value = null);
        },
      );

  Widget _controllerBody() {
    final s = side!;
    return ListenableBuilder(
      listenable: s,
      builder: (context, _) {
        final cfg = s.state.status == SessionStatus.config;
        return cfg
            ? ControllerConfigView(controller: s, onSwitchRole: () => role!.value = null)
            : ControllerRunView(controller: s);
      },
    );
  }
}
