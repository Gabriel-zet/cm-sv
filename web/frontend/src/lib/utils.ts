import { cn as mergeClasses, type ClassValue } from "cn";

export function cn(...inputs: ClassValue[]): string {
  return mergeClasses(...inputs);
}
