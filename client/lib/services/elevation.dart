import 'dart:io';

/// Whether this process runs with administrator / root rights.
///
/// The agent is a child of the UI, so this is also the privilege the normal
/// session gets; the elevated session is elevated by construction.
Future<bool> probeElevated() async {
  try {
    if (Platform.isWindows) {
      final r = await Process.run('powershell', [
        '-NoProfile',
        '-NonInteractive',
        '-Command',
        '([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent())'
            '.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)',
      ]).timeout(const Duration(seconds: 10));
      return '${r.stdout}'.trim().toLowerCase() == 'true';
    }
    final r = await Process.run('id', ['-u']).timeout(const Duration(seconds: 5));
    return '${r.stdout}'.trim() == '0';
  } catch (_) {
    return false;
  }
}
