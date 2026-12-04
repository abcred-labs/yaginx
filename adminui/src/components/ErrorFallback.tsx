import React from 'react';
import type { FallbackProps } from 'react-error-boundary';

const ErrorFallback: React.FC<FallbackProps> = ({ error, resetErrorBoundary }) => {
  const message = error instanceof Error ? error.message : '请检查网络或服务状态后重新加载。';
  return (
    <div className="mx-auto flex max-w-md flex-col items-center gap-3 py-16 text-center" role="alert">
      <span className="text-xs font-medium tracking-wide text-destructive">连接中断</span>
      <h2 className="text-lg font-semibold">此页面暂时无法加载</h2>
      <p className="text-sm text-muted-foreground">{message || '请检查网络或服务状态后重新加载。'}</p>
      <button
        className="rounded-md bg-primary px-3 py-1.5 text-sm text-primary-foreground hover:opacity-90"
        onClick={resetErrorBoundary}
      >
        重新加载
      </button>
    </div>
  );
};

export default ErrorFallback;
