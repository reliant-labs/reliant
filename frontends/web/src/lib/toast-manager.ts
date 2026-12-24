import { Code, ConnectError } from '@connectrpc/connect';
import { toast as sonnerToast } from 'sonner';
import { openStatusPage, systemStatusLinks } from '@/services/controlPlane/systemStatus';
import { parseAPIError } from './error-utils';
import { HTTPError } from './http-error';

export interface ToastOptions {
  /** Toasts sharing an id replace each other in place (loading -> success/error). */
  id?: string | number;
  /** error() only: the toast's button, in place of Copy or System status (say, "Open chat"). */
  action?: { label: string; onClick: () => void };
  duration?: number;
  dismissible?: boolean;
  position?:
    | 'top-left'
    | 'top-center'
    | 'top-right'
    | 'bottom-left'
    | 'bottom-center'
    | 'bottom-right';
}

/**
 * Whether `error` looks like the service being down rather than the request
 * being wrong: a 502/503/504, a Connect `unavailable`, or a request that never
 * got an answer. Those are the errors that say "try again later", so their
 * toast offers the status page instead of Copy (where there is one).
 */
export function isOutageShaped(error: unknown): boolean {
  if (error instanceof HTTPError) return [502, 503, 504].includes(error.response.status);
  if (error instanceof ConnectError) return error.code === Code.Unavailable;
  if (error instanceof Error) return error.message.includes('Failed to fetch') || error.message.includes('NetworkError');
  return false;
}

const defaultOptions: ToastOptions = {
  duration: 4000,
  dismissible: true,
  position: 'top-center',
};

class ToastManager {
  private static instance: ToastManager;

  private constructor() {}

  static getInstance(): ToastManager {
    if (!ToastManager.instance) {
      ToastManager.instance = new ToastManager();
    }
    return ToastManager.instance;
  }

  success(message: string, options?: ToastOptions) {
    sonnerToast.success(message, {
      id: options?.id,
      duration: options?.duration || defaultOptions.duration,
      dismissible: true,
    });
  }

  async error(error: unknown, options?: ToastOptions) {
    const message = await this.formatError(error);
    const description = this.getErrorDescription(error);
    const statusPageUrl = isOutageShaped(error) ? systemStatusLinks()?.pageUrl : undefined;

    sonnerToast.error(message, {
      id: options?.id,
      duration: options?.duration || 6000,
      dismissible: true,
      description,
      action:
        options?.action ??
        (statusPageUrl
          ? { label: 'System status', onClick: () => openStatusPage(statusPageUrl) }
          : {
              label: 'Copy',
              onClick: () => {
                const fullMessage = description ? `${message}\n${description}` : message;
                navigator.clipboard.writeText(fullMessage);
                sonnerToast.success('Copied to clipboard', { duration: 2000 });
              },
            }),
    });
  }

  warning(message: string, options?: ToastOptions) {
    sonnerToast.warning(message, {
      id: options?.id,
      duration: options?.duration || 5000,
      dismissible: true,
    });
  }

  info(message: string, options?: ToastOptions) {
    sonnerToast.info(message, {
      id: options?.id,
      duration: options?.duration || defaultOptions.duration,
      dismissible: true,
    });
  }

  loading(message: string, options?: ToastOptions) {
    return sonnerToast.loading(message, {
      id: options?.id,
      dismissible: true,
    });
  }

  promise<T>(
    promise: Promise<T>,
    {
      loading,
      success,
      error,
    }: {
      loading: string;
      success: string | ((data: T) => string);
      error: string | ((error: unknown) => string);
    }
  ) {
    return sonnerToast.promise(promise, {
      loading,
      success,
      error: async (err: unknown) => {
        const errorMessage = typeof error === 'function' ? error(err) : error;
        const formatted = await this.formatError(err);
        return `${errorMessage}: ${formatted}`;
      },
    });
  }

  dismiss(toastId?: string | number) {
    if (toastId) {
      sonnerToast.dismiss(toastId);
    } else {
      sonnerToast.dismiss();
    }
  }

  // Generic clickable/info toast
  notify(
    message: string,
    options?: ToastOptions & {
      description?: string;
      action?: { label: string; onClick: () => void };
    }
  ) {
    sonnerToast(message, {
      id: options?.id,
      duration: options?.duration || defaultOptions.duration,
      dismissible: true,
      description: options?.description,
      action: options?.action,
    });
  }

  private async formatError(error: unknown): Promise<string> {
    if (error instanceof HTTPError) {
      return await parseAPIError(error);
    }

    if (error instanceof Error) {
      // Check for network errors
      if (error.message.includes('Failed to fetch') || error.message.includes('NetworkError')) {
        return 'Network error: Unable to connect to the server';
      }

      // Check for timeout errors
      if (error.message.includes('timeout') || error.message.includes('Timeout')) {
        return 'Request timed out. Please try again.';
      }

      return error.message;
    }

    if (typeof error === 'string') {
      return error;
    }

    return 'An unexpected error occurred';
  }

  private getErrorDescription(error: unknown): string | undefined {
    if (error instanceof HTTPError) {
      const status = error.response.status;
      const statusText = error.response.statusText;

      switch (status) {
        case 400:
          return 'The request was invalid. Please check your input.';
        case 401:
          return 'You are not authenticated. Please log in.';
        case 403:
          return 'You do not have permission to perform this action.';
        case 404:
          return 'The requested resource was not found.';
        case 429:
          return 'Too many requests. Please try again later.';
        case 500:
          return 'Server error. Please try again later.';
        case 502:
          return 'Bad gateway. The server is temporarily unavailable.';
        case 503:
          return 'Service unavailable. Please try again later.';
        default:
          return `HTTP ${status}: ${statusText}`;
      }
    }

    return undefined;
  }
}

export const toast = ToastManager.getInstance();
