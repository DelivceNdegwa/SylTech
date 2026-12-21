# Syltech server on AWS (us-east-1). The instance itself already exists ("Syltech", created in the console);
# Terraform owns what must stay stable around it: a fixed public IP (routers dial it for their WireGuard
# tunnel, Safaricom posts payment results to it) and the firewall openings beyond SSH/HTTP/HTTPS.
#   terraform init && terraform apply
# Resizing the instance and its disk is a one-off done with the AWS CLI (see infra/README.md).

terraform {
  required_version = ">= 1.6"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 6.0" }
  }
}

provider "aws" {
  region = var.region
  default_tags { tags = { Project = "syltech" } }
}

variable "region" {
  type    = string
  default = "us-east-1"
}

variable "instance_id" {
  type        = string
  description = "The existing Syltech instance."
  default     = "i-06066b3931edef6c8"
}

data "aws_instance" "syltech" {
  instance_id = var.instance_id
}

# A fixed public IP: it survives stop/start and resizing, so router scripts and callback URLs never change.
resource "aws_eip" "syltech" {
  domain = "vpc"
  tags   = { Name = "syltech" }
}

resource "aws_eip_association" "syltech" {
  instance_id   = data.aws_instance.syltech.id
  allocation_id = aws_eip.syltech.id
}

# Router tunnels (WireGuard) and HTTP/3. SSH, 80 and 443/tcp are already open on the instance's group.
locals {
  security_group_id = tolist(data.aws_instance.syltech.vpc_security_group_ids)[0]
}

resource "aws_vpc_security_group_ingress_rule" "wireguard" {
  security_group_id = local.security_group_id
  description       = "Router tunnels (WireGuard)"
  ip_protocol       = "udp"
  from_port         = 51820
  to_port           = 51820
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_vpc_security_group_ingress_rule" "openvpn" {
  security_group_id = local.security_group_id
  description       = "RouterOS 6 tunnels (OpenVPN)"
  ip_protocol       = "tcp"
  from_port         = 1194
  to_port           = 1194
  cidr_ipv4         = "0.0.0.0/0"
}

resource "aws_vpc_security_group_ingress_rule" "http3" {
  security_group_id = local.security_group_id
  description       = "HTTP/3 (QUIC)"
  ip_protocol       = "udp"
  from_port         = 443
  to_port           = 443
  cidr_ipv4         = "0.0.0.0/0"
}

output "public_ip" {
  value = aws_eip.syltech.public_ip
}

output "domain" {
  description = "Free HTTPS name for the server until a real domain is pointed at public_ip."
  value       = "${replace(aws_eip.syltech.public_ip, ".", "-")}.sslip.io"
}

# When the whole server is down nothing on it can raise an alarm, so AWS watches it from outside (free: the first
# 10 alarms cost nothing). A failed AWS-side check (the host hardware) moves the instance to healthy hardware, same
# IP and disk; a failed instance check (the OS hung, out of memory) reboots it. Both after 2 minutes.
resource "aws_cloudwatch_metric_alarm" "recover" {
  alarm_name          = "syltech-recover"
  alarm_description   = "AWS's host for the Syltech server failed: move the instance to healthy hardware."
  namespace           = "AWS/EC2"
  metric_name         = "StatusCheckFailed_System"
  dimensions          = { InstanceId = data.aws_instance.syltech.id }
  statistic           = "Maximum"
  period              = 60
  evaluation_periods  = 2
  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = 1
  alarm_actions       = ["arn:aws:automate:${var.region}:ec2:recover"]
}

resource "aws_cloudwatch_metric_alarm" "reboot" {
  alarm_name          = "syltech-reboot"
  alarm_description   = "The Syltech server stopped answering AWS's checks (hung or out of memory): reboot it."
  namespace           = "AWS/EC2"
  metric_name         = "StatusCheckFailed_Instance"
  dimensions          = { InstanceId = data.aws_instance.syltech.id }
  statistic           = "Maximum"
  period              = 60
  evaluation_periods  = 3
  comparison_operator = "GreaterThanOrEqualToThreshold"
  threshold           = 1
  alarm_actions       = ["arn:aws:automate:${var.region}:ec2:reboot"]
}
