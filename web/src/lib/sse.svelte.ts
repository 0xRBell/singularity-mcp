import type { SSEMessage } from './types';

export type ConnectionState = 'connecting' | 'connected' | 'reconnecting';

export function createSSEClient(onMessage: (msg: SSEMessage) => void) {
  let state = $state<ConnectionState>('connecting');
  let source: EventSource | null = null;

  const eventTypes: SSEMessage['type'][] = [
    'session.updated',
    'run.updated',
    'run.event',
    'permission.requested',
    'permission.resolved',
  ];

  function connect() {
    if (source) {
      source.close();
    }
    state = 'connecting';
    source = new EventSource('/api/events');

    source.onopen = () => {
      state = 'connected';
    };

    source.onerror = () => {
      state = 'reconnecting';
    };

    for (const evType of eventTypes) {
      source.addEventListener(evType, (ev) => {
        try {
          const parsed = JSON.parse((ev as MessageEvent).data) as SSEMessage;
          onMessage(parsed);
        } catch {
          // Ignore malformed frames
        }
      });
    }
  }

  function disconnect() {
    source?.close();
    source = null;
  }

  return {
    get state() {
      return state;
    },
    connect,
    disconnect,
  };
}
