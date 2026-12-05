package oss

import "time"

// Record 是上传业务和仓储共用的记录。
// 只映射查询列名，表结构及写入规则由各方言实体定义。
type Record struct {
	ID                 uint64     `gorm:"column:id"`
	Scene              string     `gorm:"column:scene"`
	BucketType         string     `gorm:"column:bucket_type"`
	ObjectKey          string     `gorm:"column:object_key"`
	WatermarkObjectKey string     `gorm:"column:watermark_object_key"`
	FileExt            string     `gorm:"column:file_ext"`
	FileSize           int64      `gorm:"column:file_size"`
	ActualFileSize     *int64     `gorm:"column:actual_file_size"`
	Status             uint8      `gorm:"column:status"`
	ConfirmedAt        *time.Time `gorm:"column:confirmed_at"`
	CreatedAt          time.Time  `gorm:"column:created_at"`
	UpdatedAt          time.Time  `gorm:"column:updated_at"`
}

const (
	Pending uint8 = 1 // 申请成功，等待确认。
	Success uint8 = 2 // 已完成上传。
)

// ObjectRef 包含生成对象访问地址所需的字段。只取原图时省略水印 Key。
type ObjectRef struct {
	ID                 uint64 `gorm:"column:id"`
	BucketType         string `gorm:"column:bucket_type"`
	ObjectKey          string `gorm:"column:object_key"`
	WatermarkObjectKey string `gorm:"column:watermark_object_key"`
}
