// Package orgwrite 是服务端直写 sync_objects 的那条通道：取版本号、落库、把一次用户
// 操作的多次写入并成一个事务，并在提交之后广播一次。
package orgwrite
