import { pollWhileVisible } from "@/lib/pollWhileVisible";
import { useEffect, useRef } from "react";
import { useAppDispatch, useAppSelector } from "@/app/hooks";
import { appActions } from "@/app/store";
import { deliverScheduleNotifications } from "./notifications";

export function ScheduleNotifications() {
  const dispatch = useAppDispatch();
  const authExpired = useAppSelector(state => state.app.authExpired);
  const shown = useRef(new Set<string>());
  useEffect(() => {
    if (authExpired) return;
    return pollWhileVisible(async (signal) => {
      try {
        await deliverScheduleNotifications(shown.current, message => dispatch(appActions.showToast(message)), signal);
      } catch {
        // 未送达的通知留在服务端，下次再试。
      }
      return 30000;
    });
  }, [dispatch, authExpired]);
  return null;
}
