import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:path/path.dart' as p;
import 'package:tether_desktop_gui/agent/log_tail.dart';

void main() {
  late Directory dir;
  late File log;
  late LogTail tail;
  late List<String> got;

  setUp(() {
    dir = Directory.systemTemp.createTempSync('tether-tail-test');
    log = File(p.join(dir.path, 'agent.log'));
    log.writeAsStringSync('');
    tail = LogTail(log.path);
    got = [];
    tail.lines.listen(got.add);
  });

  tearDown(() async {
    await tail.dispose();
    dir.deleteSync(recursive: true);
  });

  Future<void> settle() => Future<void>.delayed(Duration.zero);

  test('emits only complete lines and keeps the partial one', () async {
    log.writeAsStringSync('first\nsecond', mode: FileMode.append, flush: true);
    tail.pump();
    await settle();
    expect(got, ['first']);

    log.writeAsStringSync('-rest\n', mode: FileMode.append, flush: true);
    tail.pump();
    await settle();
    expect(got, ['first', 'second-rest']);
  });

  test('a multi-byte character split across two reads survives', () async {
    final head = log.openSync(mode: FileMode.append);
    head.writeFromSync([0xE7, 0x9B]); // first two bytes of 目
    head.closeSync();
    tail.pump();
    await settle();
    expect(got, isEmpty);

    final rest = log.openSync(mode: FileMode.append);
    rest.writeFromSync([0xAE, 0x0A]);
    rest.closeSync();
    tail.pump();
    await settle();
    expect(got, ['目']);
  });

  test('a file that shrank restarts from the beginning', () async {
    log.writeAsStringSync('an old and much longer line\n', mode: FileMode.append, flush: true);
    tail.pump();
    await settle();
    expect(got, ['an old and much longer line']);

    log.writeAsStringSync('new\n', flush: true); // truncates to fewer bytes
    tail.pump();
    await settle();
    expect(got, ['an old and much longer line', 'new']);
  });

  test('the periodic timer picks up appended lines', () async {
    tail.start();
    log.writeAsStringSync('timed\n', mode: FileMode.append, flush: true);
    await Future<void>.delayed(const Duration(milliseconds: 500));
    expect(got, ['timed']);
  });
}
