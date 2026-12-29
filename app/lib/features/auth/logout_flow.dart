import 'package:material_ui/material_ui.dart';

import '../../l10n.dart';

/// Shared logout confirmation & server-revocation error recovery flow.
/// Eliminates duplicate logout dialogs across WorkspaceShell, EmailsScreen, and SettingsScreen.

Future<void> confirmAndLogout({
  required BuildContext context,
  required S s,
  required String login,
  required Future<String?> Function() onLogout,
  Future<void> Function()? onForceLocalLogout,
}) async {
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(s.t('Выйти?', 'Sign out?')),
      content: Text(s.t('Ты вошёл как $login.', 'Signed in as $login.')),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(ctx, false),
          child: Text(s.cancel),
        ),
        FilledButton(
          onPressed: () => Navigator.pop(ctx, true),
          child: Text(s.logout),
        ),
      ],
    ),
  );
  if (ok != true || !context.mounted) return;
  await performServerLogout(
    context: context,
    s: s,
    onLogout: onLogout,
    onForceLocalLogout: onForceLocalLogout,
  );
}

Future<void> performServerLogout({
  required BuildContext context,
  required S s,
  required Future<String?> Function() onLogout,
  Future<void> Function()? onForceLocalLogout,
}) async {
  final err = await onLogout();
  if (err == null || !context.mounted) return;
  final choice = await showDialog<String>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(
        s.t(
          'Выход не подтверждён сервером',
          'Logout not confirmed by server',
        ),
      ),
      content: Text(
        s.t(
          'Не удалось отозвать сессию на сервере: $err\n\nСессия на сервере может оставаться активной.',
          'Failed to revoke session on server: $err\n\nYour server session may still remain active.',
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(ctx, 'cancel'),
          child: Text(s.t('Остаться', 'Stay')),
        ),
        if (onForceLocalLogout != null)
          TextButton(
            onPressed: () => Navigator.pop(ctx, 'local'),
            child: Text(s.t('Очистить только здесь', 'Clear locally only')),
          ),
        FilledButton(
          onPressed: () => Navigator.pop(ctx, 'retry'),
          child: Text(s.t('Повторить выход', 'Retry logout')),
        ),
      ],
    ),
  );
  if (!context.mounted) return;
  if (choice == 'retry') {
    await performServerLogout(
      context: context,
      s: s,
      onLogout: onLogout,
      onForceLocalLogout: onForceLocalLogout,
    );
  } else if (choice == 'local') {
    await onForceLocalLogout?.call();
  }
}

Future<bool> confirmLogoutAll({
  required BuildContext context,
  required S s,
}) async {
  final ok = await showDialog<bool>(
    context: context,
    builder: (ctx) => AlertDialog(
      title: Text(
        s.t('Выйти на всех устройствах?', 'Sign out on all devices?'),
      ),
      content: Text(
        s.t(
          'Все активные сессии и текущая привязка Telegram будут немедленно отозваны. Потребуется повторный вход.',
          'All active sessions and your current Telegram binding will be revoked immediately. You will need to sign in again.',
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(ctx, false),
          child: Text(s.cancel),
        ),
        FilledButton(
          onPressed: () => Navigator.pop(ctx, true),
          child: Text(s.t('Выйти везде', 'Sign out everywhere')),
        ),
      ],
    ),
  );
  return ok == true;
}
