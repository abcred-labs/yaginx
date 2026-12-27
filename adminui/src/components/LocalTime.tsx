import dayjs from "dayjs";
import React from "react";

export const LocalTime: React.FC<{ timestamp?: number | string | null; format?: string | null }> = ({
  timestamp,
  format = "YYYY-MM-DD HH:mm:ss",
}) => {
  if (timestamp === null || timestamp === undefined || timestamp === "") {
    return <>-</>;
  }
  const numericTimestamp = typeof timestamp === "string" ? Number(timestamp) : timestamp;
  if (!Number.isFinite(numericTimestamp) || numericTimestamp <= 0) {
    return <>-</>;
  }
  return <>{dayjs(numericTimestamp * 1000).format(format ?? "YYYY-MM-DD HH:mm:ss")}</>;
};
