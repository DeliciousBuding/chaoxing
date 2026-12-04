import type { Role } from "./api";

export const roleLabels: Record<Role, string> = {
  owner: "所有者",
  admin: "管理员",
  operator: "操作员",
  viewer: "只读"
};

export const assignableRoles: Record<Role, Role[]> = {
  owner: ["admin", "operator", "viewer"],
  admin: ["operator", "viewer"],
  operator: [],
  viewer: []
};
