import { useEffect, useState } from "react";
import { AccessibilityInfo, Animated, StyleSheet, Text, View } from "react-native";
import { usePalette } from "../lib/theme";

/** Inline, next to the latest turn, rather than persistent header chrome. */
export function ChatRunningIndicator({ label, live }: { label: string; live: boolean }) {
  const c = usePalette();
  const [reducedMotion, setReducedMotion] = useState(true);
  const [dots] = useState(() => Array.from({ length: 3 }, () => new Animated.Value(0)));
  useEffect(() => {
    if (!live) return;
    let mounted = true;
    void AccessibilityInfo.isReduceMotionEnabled()
      .then((enabled) => {
        if (mounted) setReducedMotion(enabled);
      })
      .catch(() => {});
    const subscription = AccessibilityInfo.addEventListener(
      "reduceMotionChanged",
      setReducedMotion,
    );
    return () => {
      mounted = false;
      subscription.remove();
    };
  }, [live]);
  useEffect(() => {
    if (!live || reducedMotion) return;
    const animation = Animated.loop(
      Animated.sequence([
        Animated.stagger(
          105,
          dots.map((dot) =>
            Animated.sequence([
              Animated.timing(dot, {
                toValue: 1,
                duration: 160,
                useNativeDriver: true,
                isInteraction: false,
              }),
              Animated.timing(dot, {
                toValue: 0,
                duration: 180,
                useNativeDriver: true,
                isInteraction: false,
              }),
            ]),
          ),
        ),
        Animated.delay(240),
      ]),
    );
    animation.start();
    return () => {
      animation.stop();
      dots.forEach((dot) => dot.setValue(0));
    };
  }, [dots, live, reducedMotion]);

  return (
    <View style={styles.row}>
      <Text accessibilityLiveRegion="polite" style={[styles.label, { color: c.quiet }]}>
        {label}
      </Text>
      {live ? (
        <View
          style={styles.dots}
          accessibilityElementsHidden
          importantForAccessibility="no-hide-descendants"
        >
          {dots.map((dot, index) => (
            <Animated.View
              key={index}
              style={[
                styles.dot,
                {
                  backgroundColor: c.action,
                  transform: [
                    { translateY: dot.interpolate({ inputRange: [0, 1], outputRange: [0, -3] }) },
                  ],
                },
              ]}
            />
          ))}
        </View>
      ) : null}
    </View>
  );
}

const styles = StyleSheet.create({
  row: {
    alignSelf: "center",
    width: "100%",
    maxWidth: 720,
    paddingHorizontal: 20,
    paddingTop: 5,
    paddingBottom: 12,
    flexDirection: "row",
    alignItems: "center",
    gap: 8,
  },
  label: { fontSize: 14, flexShrink: 1, lineHeight: 20 },
  dots: { flexDirection: "row", alignItems: "center", gap: 4 },
  dot: { width: 5, height: 5, borderRadius: 3 },
});
