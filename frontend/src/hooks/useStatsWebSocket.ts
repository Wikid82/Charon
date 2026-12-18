import { useEffect, useRef, useState } from 'react';

import { connectStatsWebSocket, type StatsPushMessage, type StatsSummary} from '../api/stats';

/**
 * Maximum time without any inbound message before the feed is considered stale.
 * The backend broadcasts at most every 5s when there is traffic, so this leaves
 * roughly 3x margin for jitter before falling back to REST polling.
 */
export const STALE_TIMEOUT_MS = 15_000;

export interface UseStatsWebSocketResult {
  /**
   * True only while the socket is open AND a message has arrived within
   * STALE_TIMEOUT_MS. Consumers use this to decide whether REST polling can stop.
   */
  connected: boolean;
  lastMessage: StatsPushMessage | null;
  latestSummary: StatsSummary | null;
}

/**
 * Connects to the stats WebSocket endpoint and tracks real-time summary updates.
 * `connected` is a liveness signal: it flips false when the socket closes or
 * goes silent for longer than STALE_TIMEOUT_MS. Cleans up the WebSocket
 * connection and pending watchdog timer on unmount.
 */
export function useStatsWebSocket(): UseStatsWebSocketResult {
  const [connected, setConnected] = useState(false);
  const [lastMessage, setLastMessage] = useState<StatsPushMessage | null>(null);
  const [latestSummary, setLatestSummary] = useState<StatsSummary | null>(null);
  const staleTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    const clearStaleTimer = () => {
      if (staleTimerRef.current !== null) {
        clearTimeout(staleTimerRef.current);
        staleTimerRef.current = null;
      }
    };

    // (Re)arms the watchdog; if it fires, no message arrived in time.
    const armStaleTimer = () => {
      clearStaleTimer();
      staleTimerRef.current = setTimeout(() => {
        staleTimerRef.current = null;
        setConnected(false);
      }, STALE_TIMEOUT_MS);
    };

    const disconnect = connectStatsWebSocket(
      (msg) => {
        setConnected(true);
        armStaleTimer();
        setLastMessage(msg);
        if (msg.type === 'stats_update') {
          setLatestSummary(msg.data);
        }
      },
      () => {
        armStaleTimer();
      },
      undefined,
      () => {
        clearStaleTimer();
        setConnected(false);
      }
    );

    return () => {
      clearStaleTimer();
      disconnect();
    };
  }, []);

  return { connected, lastMessage, latestSummary };
}
