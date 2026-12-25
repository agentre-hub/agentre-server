import { useEffect, useState } from "react";

/** 页面开着时「几分钟前」与「今天」要跟着走：每分钟换一次的此刻。 */
export function useNow(): number {
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 60_000);
    return () => clearInterval(timer);
  }, []);
  return now;
}
