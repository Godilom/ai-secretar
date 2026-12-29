import { createContext, use, useCallback, useEffect, useState, type ReactNode } from 'react';
import { Pressable, StyleSheet, View } from 'react-native';
import { useSafeAreaInsets } from 'react-native-safe-area-context';

import { Text } from './text';
import { radius, useTheme } from './theme';

const VISIBLE_MS = 5_000;

interface Toast {
  text: string;
  action?: { label: string; onPress: () => void };
}

const ToastContext = createContext<((toast: Toast) => void) | null>(null);

/** Показать плашку внизу экрана. Новая заменяет предыдущую */
export function useToast(): (toast: Toast) => void {
  const show = use(ToastContext);
  if (!show) throw new Error('Нет ToastProvider выше по дереву');
  return show;
}

export function ToastProvider({ children }: { children: ReactNode }) {
  const theme = useTheme();
  const insets = useSafeAreaInsets();
  const [toast, setToast] = useState<Toast | null>(null);
  const hide = useCallback(() => {
    setToast(null);
  }, []);

  useEffect(() => {
    if (!toast) return undefined;
    const timer = setTimeout(hide, VISIBLE_MS);
    return () => {
      clearTimeout(timer);
    };
  }, [toast, hide]);

  return (
    <ToastContext value={setToast}>
      {children}
      {toast && (
        // Выше нижней панели с кнопками — чтобы не закрывать их
        <View style={[styles.place, { bottom: insets.bottom + 84 }]} pointerEvents="box-none">
          <View
            accessibilityRole="alert"
            accessibilityLiveRegion="polite"
            style={[styles.toast, { backgroundColor: theme.toast }]}
          >
            <Text color="onToast" style={styles.text}>
              {toast.text}
            </Text>
            {toast.action && (
              <Pressable
                accessibilityRole="button"
                onPress={() => {
                  hide();
                  toast.action?.onPress();
                }}
                style={styles.action}
              >
                <Text color="toastAction" weight="700">
                  {toast.action.label}
                </Text>
              </Pressable>
            )}
          </View>
        </View>
      )}
    </ToastContext>
  );
}

const styles = StyleSheet.create({
  place: { position: 'absolute', left: 16, right: 16, alignItems: 'center' },
  toast: {
    flexDirection: 'row',
    alignItems: 'center',
    width: '100%',
    maxWidth: 560,
    paddingLeft: 16,
    borderRadius: radius.medium,
  },
  text: { flex: 1, paddingVertical: 14, paddingRight: 12 },
  action: { minHeight: 48, paddingHorizontal: 16, justifyContent: 'center' },
});
