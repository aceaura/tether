import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:tether_desktop_gui/agent/models.dart';
import 'package:tether_desktop_gui/state/controller_controller.dart';
import 'package:tether_desktop_gui/theme.dart';
import 'package:tether_desktop_gui/ui/controller_config_view.dart';
import 'package:tether_desktop_gui/ui/controller_run_view.dart';
import 'package:tether_desktop_gui/ui/role_view.dart';

void main() {
  testWidgets('role picker selects a role and reports it', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    ClientRole? picked;
    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: RoleView(onPick: (r) => picked = r)),
    ));
    await tester.pump();

    expect(find.byKey(const Key('role-agent')), findsOneWidget);
    expect(find.byKey(const Key('role-controller')), findsOneWidget);
    expect(find.text('以代理端继续'), findsOneWidget);

    await tester.tap(find.byKey(const Key('role-controller')));
    await tester.pump();
    expect(find.text('以操控端继续'), findsOneWidget);

    await tester.tap(find.byKey(const Key('role-continue')));
    await tester.pump();
    expect(picked, ClientRole.controller);
  });

  testWidgets('controller config and run views build', (tester) async {
    await tester.binding.setSurfaceSize(const Size(1100, 720));
    final c = ControllerController();
    addTearDown(c.dispose);

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ControllerConfigView(controller: c)),
    ));
    await tester.pump();
    expect(find.byKey(const Key('controller-code-input')), findsOneWidget);
    expect(find.byKey(const Key('controller-start')), findsOneWidget);

    c.state.status = SessionStatus.paired;
    c.state.sessionName = 'box';
    c.state.sid = '9f3a2b';
    c.state.host = 'workstation';
    c.state.os = 'windows';
    c.state.arch = 'amd64';
    c.state.policy = 'confirm';
    c.state.mode = 'gui';
    c.state.shell = 'powershell';
    c.state.ttlLeftSec = 3600;
    c.logs.add(LogEvent(DateTime.now(), LogTag.input, 'injected=2 · 5ms',
        purpose: 'open the terminal and focus the prompt'));
    c.logs.add(LogEvent(DateTime.now(), LogTag.screen, 'capture level=0 · 1280x720'));
    c.notifyListeners();

    await tester.pumpWidget(MaterialApp(
      theme: buildTheme(),
      home: Scaffold(body: ControllerRunView(controller: c)),
    ));
    await tester.pump();
    expect(find.byKey(const Key('session-name')), findsOneWidget);
    expect(find.byKey(const Key('log-purpose')), findsOneWidget);
    expect(find.textContaining('open the terminal'), findsOneWidget);
    expect(find.byKey(const Key('copy-skill')), findsOneWidget);
  });
}
